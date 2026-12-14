import { OwnTerminalAgents } from '../../products/work/OwnTerminalAgents'
import { RemoveArchived } from '../chat/ArchivedRemovalDialog'
import { Fragment, useEffect, useRef, useState, type DragEvent, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { ChevronRight, Cog, FileText, Globe, LayoutDashboard, ListChecks, MoreHorizontal, PanelRight, PinOff, Terminal as TerminalIcon, Users, Workflow, X } from 'lucide-react'
import { AgentActionsMenu, useCrewAgentsStore, type CrewAgentRow, type CrewClosedAgent } from '../chat/AgentCard'
import { AgentMark, latestTime } from '../chat/AgentIcon'
import { ownerShortName } from '../chat/chatTabName'
import { agentTeamShareFromRow } from '../chat/AgentInTeamMark'
import { useAgentMenuState, type AgentMenuState } from '../chat/agentMenuState'
import { useChatStore } from '../../stores/useChatStore'
import { chatSessionInfo, chatSessionRuntime, pickFresherRuntime } from '../../utils/chatSessionInfo'
import { useShallow } from 'zustand/react/shallow'
import { openAgentTab } from '../../utils/openAgentTab'
import { hasActiveSessionWork } from '../../utils/activitySessions'
import { runtimeNeedsUserInput } from '../../utils/runtimeActivity'
import { agentSetupForTab, teamAgentFor, teamAgentForTab, useTeamTab } from '../../products/work/teamApi'
import { openTeammateAgent } from '../../products/work/openTeammateAgent'
import { closeTerminalConversation, useShownTerminalConversation } from '../../products/work/terminalConversationSelection'
import { useProjectDashboardPage } from '../../products/work/projectDashboardOpen'
import { useProjectWorkflowPage } from '../../products/work/projectWorkflowOpen'
import { closeSidebarToolTab, useProjectSidebarToolTabs, useShownSidebarToolTab, useSidebarToolTabsStore, type SidebarPageKind, type SidebarToolTab } from '../../products/work/sidebarToolTabs'
import { sidebarPageUnavailableReason, useSidebarPageRegistrations } from '../../products/work/sidebarPageRegistry'
import { useDeveloperMode } from '../../products/work/useDeveloperTools'
import { groupNames, useAgentGroups, useAgentGroupsStore } from './agentGroups'
import { moveSidebarRow, sidebarAgentId, sidebarGroupId, sidebarRowsInOrder, useSidebarAgentOrder } from './sidebarAgentOrder'

import { sidebarAgentDisclosureClass, sidebarAgentListClass, sidebarContainsActiveRowClass, sidebarGroupHeaderClass, sidebarSelectedRowClass } from './sidebarAgentLayout'
import { AgentRowLine, agentRowThemeProps } from './SidebarAgentRowLine'
import { useProjectActiveWatches, useProjectPendingDrafts, type SessionPendingDrafts } from './SidebarWatchMarks'
import type { SessionActiveWatches } from '../../utils/slackWaits'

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

/** Folded groups and fork trees, per Crew, in this browser (how the menu looks; nothing about the agents).
 * Groups and parent fork/worker trees default to open and only fold when the user explicitly clicks the fold arrow (#7297). */
function useFolds(projectId: string) {
  const groupStorageKey = `agentworks.sidebar.folds.${projectId}`
  const forkStorageKey = `agentworks.sidebar.forkExpanded.${projectId}`
  const [groupFolds, setGroupFolds] = useState<Set<string>>(() => {
    try {
      const saved = JSON.parse(window.localStorage.getItem(groupStorageKey) || '[]') as string[]
      return new Set(saved.filter(key => !key.startsWith('agent:')))
    } catch { return new Set() }
  })
  const [forkExpanded, setForkExpanded] = useState<Record<string, boolean>>(() => {
    const out: Record<string, boolean> = {}
    try {
      const legacy = JSON.parse(window.localStorage.getItem(groupStorageKey) || '[]') as string[]
      for (const key of legacy) {
        if (key.startsWith('agent:')) out[key] = false
      }
    } catch { /* ignore */ }
    try {
      const saved = JSON.parse(window.localStorage.getItem(forkStorageKey) || '{}') as Record<string, unknown>
      for (const [key, value] of Object.entries(saved)) {
        if (typeof value === 'boolean') out[key] = value
      }
    } catch { /* ignore */ }
    return out
  })
  const persistGroups = (next: Set<string>) => {
    try { window.localStorage.setItem(groupStorageKey, JSON.stringify([...next])) } catch { /* the fold lasts until reload */ }
  }
  const persistForks = (next: Record<string, boolean>) => {
    try { window.localStorage.setItem(forkStorageKey, JSON.stringify(next)) } catch { /* the fold lasts until reload */ }
  }
  const isGroupFolded = (key: string) => groupFolds.has(key)
  const isAgentFolded = (key: string) => forkExpanded[key] === false
  const toggleGroupFold = (key: string) => setGroupFolds(current => {
    const next = new Set(current)
    if (next.has(key)) next.delete(key); else next.add(key)
    persistGroups(next)
    return next
  })
  const toggleAgentFold = (key: string, currentlyFolded: boolean) => setForkExpanded(current => {
    const next = { ...current, [key]: currentlyFolded }
    persistForks(next)
    return next
  })
  const unfold = (key: string) => {
    if (key.startsWith('agent:')) {
      setForkExpanded(current => {
        if (current[key] === true) return current
        const next = { ...current, [key]: true }
        persistForks(next)
        return next
      })
      return
    }
    setGroupFolds(current => {
      if (!current.has(key)) return current
      const next = new Set(current)
      next.delete(key)
      persistGroups(next)
      return next
    })
  }
  return { isGroupFolded, isAgentFolded, toggleGroupFold, toggleAgentFold, unfold }
}

/** One state resolver for both live tabs and loaded rows from other projects (local or remote). */
function useSidebarAgentState(projectId: string, agent: CrewAgentRow): AgentMenuState {
  const sessionId = agent.sessionId
  const resolvedTabId = useChatStore(state => {
    if (state.chatTabs[agent.tabId]) return agent.tabId
    if (!sessionId) return undefined
    return Object.values(state.chatTabs).find(tab => tab.sessionId === sessionId && tab.metadata?.agentProfileProjectId === projectId)?.tabId
  })
  const localState = useAgentMenuState(
    resolvedTabId || (sessionId ? `sidebar:${projectId}:${sessionId}` : agent.tabId),
    agent.activity || undefined,
    !resolvedTabId && sessionId ? { sessionId } : undefined,
  )
  if (localState || !agent.remote) return localState
  if (agent.activity === 'waiting' || runtimeNeedsUserInput(agent.session)) return 'waiting'
  if (agent.activity === 'running' || (agent.session && hasActiveSessionWork(agent.session))) return 'running'
  return null
}

/** One dot for a folded group or tree when anything inside works, waits or has a new reply (each member's own mark). */
function MemberMark({ projectId, agent, hasPendingDraft = false }: { projectId: string; agent: CrewAgentRow; hasPendingDraft?: boolean }) {
  const state = useSidebarAgentState(projectId, agent)
  const effective: AgentMenuState = hasPendingDraft ? 'waiting' : state
  return effective ? <AgentMark state={effective} dot /> : null
}
function FoldedMarks({ projectId, agents, pendingDraftsFor }: { projectId: string; agents: CrewAgentRow[]; pendingDraftsFor?: (agent: CrewAgentRow) => SessionPendingDrafts | undefined }) {
  return <span className="flex shrink-0 [&>*+*]:hidden">{agents.map(agent => <MemberMark key={agent.tabId} projectId={projectId} agent={agent} hasPendingDraft={(pendingDraftsFor?.(agent)?.count ?? 0) > 0} />)}</span>
}

// Fold arrows sit at the right end of the row, like the project heading's, so rows keep the usual left edge and
// nothing hangs outside the menu (owner, 19 Nov).
const chevronCell = 'grid h-[30px] w-5 shrink-0 place-items-center rounded text-muted-foreground hover:bg-muted hover:text-foreground max-md:min-h-10'
const nestedChevronCell = 'grid h-[26px] w-5 shrink-0 place-items-center rounded text-muted-foreground/80 hover:bg-muted hover:text-foreground max-md:min-h-9'
const foldArrow = (open: boolean) => <ChevronRight aria-hidden="true" className={`h-3 w-3 shrink-0 transition-transform ${open ? 'rotate-90' : ''}`} />
const menuItem = 'flex w-full items-center gap-2 rounded-md px-2 py-1 text-left text-xs max-md:min-h-10 max-md:text-sm hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
const nameInput = 'w-full min-w-0 rounded-md border border-primary bg-background px-2 py-1 text-xs max-md:text-base'

/** One agent list for every project in the left menu (open or not): groups, fork trees, marks and disclosures stay identical when switching projects (#5744). */
export function SidebarCrewAgents({ projectId, selected, popup = false, reordering = false, onSelect, onClosedOpened, hiddenExpansion, loaded, beforeArchive, sharedKeys, sharedRows }: { sharedKeys?: ReadonlySet<string>; sharedRows?: ReactNode; beforeArchive?: ReactNode; projectId: string; selected?: boolean; popup?: boolean; reordering?: boolean; onSelect?: (tabId: string) => void; onClosedOpened?: () => void; hiddenExpansion?: [boolean, (value: boolean) => void]; loaded?: SidebarLoadedAgents }) {
  const crew = useCrewAgentsStore(state => state)
  const editable = !loaded
  const isSelectedProject = selected ?? editable
  const local = loaded ? loaded.local : true
  const connectionId = loaded?.connectionId
  // A shared server agent is a normal agent (owner, 13 Dec): your own stays in your list with the Team mark; a
  // teammate's read-only row gives way to its shared row, which lets you chat with it.
  const markShared = <T extends { key?: string; inTeam?: boolean; teamShare?: { inTeam: boolean } }>(agent: T): T =>
    agent.key && sharedKeys?.has(agent.key) ? { ...agent, inTeam: true, teamShare: { inTeam: true } } : agent
  const rawAgents = (loaded ? loaded.agents : (crew.projectId === projectId ? crew.agents : []))
    .filter(agent => !agent.ownerId || !agent.key || !sharedKeys?.has(agent.key)).map(markShared)
  const closedSource = (loaded ? loaded.closed : (crew.projectId === projectId ? (crew.closed || []) : []))
    .filter(agent => !agent.owner || !sharedKeys?.has(agent.key)).map(markShared)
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
  const nativeShown = Boolean(useShownTerminalConversation(isSelectedProject ? projectId : undefined, connectionId))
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
  const localHiddenExpansion = useState(false)
  const [showHidden, setShowHidden] = hiddenExpansion ?? localHiddenExpansion
  const [showClosed, setShowClosed] = useState(false)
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
  const { isGroupFolded, isAgentFolded, toggleGroupFold, toggleAgentFold, unfold } = useFolds(projectId)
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
  // The roster can be incomplete. An absent row does not tell us that sharing
  // changed; keep the saved group so the row can reappear with the next list.
  if (editable && (crew.projectId !== projectId || !crew.agents.length)) return <><OwnTerminalAgents projectId={projectId} />{sharedRows}{beforeArchive}</>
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
    const inTeam = agent.inTeam !== undefined || agent.teamShare !== undefined ? agent.inTeam : (share ? true : undefined)
    const teamShare = agent.teamShare ?? share
    const info = agent.info ?? (setup ? { name: agent.name, setup } : undefined)
    return { ...agent, activity, inTeam, teamShare, info }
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
  // A fork hangs under its parent when the parent is in this list; a chain that never ends at a root stays flat.
  const byKey = new Map(shown.filter(agent => agent.key).map(agent => [agent.key!, agent]))
  const parentOf = (agent: CrewAgentRow) => {
    const parent = agent.forkedFrom && agent.forkedFrom !== agent.key ? byKey.get(agent.forkedFrom) : undefined
    if (!parent) return undefined
    const seen = new Set([agent.key])
    for (let up: CrewAgentRow | undefined = parent; up; up = up.forkedFrom ? byKey.get(up.forkedFrom) : undefined) {
      if (seen.has(up.key)) return undefined
      seen.add(up.key)
    }
    return parent.key
  }
  const forks = new Map<string, CrewAgentRow[]>()
  const roots: CrewAgentRow[] = []
  for (const agent of shown) {
    const parent = parentOf(agent)
    if (parent) forks.set(parent, [...(forks.get(parent) || []), agent])
    else roots.push(agent)
  }
  const below = (agent: CrewAgentRow): CrewAgentRow[] => (forks.get(agent.key || '') || []).flatMap(child => [child, ...below(child)])
  // The agent a listed fork hangs under, when it is drawn under it.
  const nestedParent = (key?: string | null) => { const agent = key ? byKey.get(key) : undefined; const parent = agent && parentOf(agent); return parent ? byKey.get(parent) : undefined }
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
    if (!row) return undefined
    if (row.can_pair_write) {
      const reach = team?.reachable?.find(item => item.agent_id === row.id)
      if (reach?.online === false) return 'offline'
      return row.pair?.joined ? 'joined' : 'live'
    }
    return row.chat_invited ? 'view' : undefined
  }
  const pairJoinFor = (agent: CrewAgentRow): 'live' | 'joined' | 'offline' | 'hosting' | 'view' | undefined => {
    if (!agent.ownerId) {
      const ownRow = teamState ? teamAgentForTab(teamState, agent.key || '', agent.isDefault, true) : undefined
      return ownRow?.pair?.active ? 'hosting' : undefined
    }
    return pairJoinForKey(teammateKeys[agent.tabId] || agent.key)
  }
  // Explicitly shared teammate chats (Pair and View, #6037 / #7540) live directly in the normal reorderable left menu
  // with their Pair/View icon so people can drag, reorder, or place them into any group (#6007).
  const existingSharedKeys = new Set<string>([
    ...teammates.map(agent => teammateKeys[agent.tabId] || agent.key || ''),
    ...theirClosed.map(agent => agent.key),
    ...agents.filter(agent => Boolean(agent.forkedFrom && agent.ownerId)).map(agent => agent.key || ''),
  ].filter(Boolean))
  // Match listed rows to Team agents the same way their Pair marks do: a teammate tab's key is the Team key under this
  // project (`<project>:team:<key>`), so an exact key check listed the same paired chat twice (#7839).
  const listedTeamAgents = new Set([...existingSharedKeys].map(key => teamAgentFor(team?.agents, key)?.id).filter(Boolean))
  const invitedSharedRows: CrewAgentRow[] = (team?.agents || [])
    .filter(item => {
      if (item.mine || !item.chat_invited) return false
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
  const pairedTeammates = [...teammates.filter(agent => Boolean(pairJoinFor(agent))), ...invitedSharedRows]
  const pairedTheirClosed = theirClosed.filter(agent => Boolean(pairJoinForKey(agent.key)))
  const ungroupedPairTeammates = pairedTeammates.filter(agent => !groupOf(agent))
  const topDragKey = (agent: CrewAgentRow) => agent.actions?.orderKey || (agent.ownerId ? agent.key : undefined)
  const grouped = new Set(Object.keys(groups))
  const mixed = names.length > 0 || ungroupedPairTeammates.length > 0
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
    if (!saveOrder(moveSidebarRow(order, visible, id, before))) setFailed('Couldn’t save this sidebar order. Try again.')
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
        names.length === 1 &&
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
    const row = teamAgentFor(team?.agents, teammateKeys[agent.tabId] || agent.key)
    if (!row) return undefined
    const reach = team?.reachable?.find(item => item.agent_id === row.id)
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
    return <AgentRow key={agent.tabId} projectId={projectId} editable={editable} agent={editable ? dropTarget(agent, inGroupName) : agent} workerFor={workerFor(agent)} status={status(agent)} pairJoin={pairJoinFor(agent)} teamProvider={teamProviderFor(agent)} watches={watchesFor(agent)} pendingDrafts={pendingDraftsFor(agent)} active={isAgentActive(agent)} containsActive={containsActive} nested={nested} trailing={trailing}
      dragging={editable ? dragging : null} onDrag={key => { setDragging(key); setDropOn(''); setTopDrop(null) }}
      draggingGroup={editable ? draggingGroup : null} onDragGroupEnd={clearDrag}
      topDropSlot={topDropSlot}
      localReorder={localReorder}
      onTopDropChange={next => setTopDrop(current => (current === null && next === null) || (current !== null && next !== null && current.before === next.before) ? current : next)}
      onDropAtTop={dropAtTop}
      popup={popup} reordering={editable && reordering}
      person={agent.ownerId ? (agent.owner || 'Teammate') : undefined}
      groupMenu={editable ? (isRoot ? moveMenu(agent) : forkMenu(agent)) : undefined}
      canNest={editable && agent.key ? fromKey => canNestUnder(fromKey, agent) : undefined}
      onNest={editable && agent.key ? fromKey => { const source = byKey.get(fromKey); if (source) requestNestUnder(source, agent) } : undefined}
      canNestGroup={editable && agent.key ? groupName => canNestGroupUnder(groupName, agent) : undefined}
      onNestGroup={editable && agent.key ? groupName => { requestNestGroupUnder(groupName, agent) } : undefined}
      nestTargets={nestTargets}
      onNestUnder={editable ? target => { requestNestUnder(agent, target) } : undefined}
      onSelect={agent.onOpen ? () => agent.onOpen?.() : agent.ownerId && agent.key ? () => {
        openTeammateAgent(projectId, agent.key!, agent.ownerId)
        closeDrawer()
      } : onSelect || openAgent} />
  }
  // An agent and its workers/forks under it; stay open by default unless explicitly folded by the user (#7297).
  const tree = (agent: CrewAgentRow, depth = 0): ReactNode => {
    const children = forks.get(agent.key || '') || []
    const foldKey = `agent:${agent.key}`
    const hasActiveDescendant = isSelectedProject && Boolean(activeTab.tabId) && below(agent).some(isAgentActive)
    const folded = isAgentFolded(foldKey)
    const hasExpandedChildren = !folded && children.length > 0
    const forkControl = children.length > 0 ? <span className="flex shrink-0 items-center gap-0.5 pr-0.5">
      {folded && <span title={`${below(agent).length} fork${below(agent).length > 1 ? 's' : ''}`} className="flex shrink-0 items-center gap-1 pl-1 text-[11px] tabular-nums text-muted-foreground">{below(agent).length}<FoldedMarks projectId={projectId} agents={below(agent)} pendingDraftsFor={pendingDraftsFor} /></span>}
      <button type="button" aria-label={`${folded ? 'Show' : 'Hide'} forks of ${agent.name}`} aria-expanded={!folded} onClick={() => toggleAgentFold(foldKey, folded)} className={depth > 0 ? nestedChevronCell : chevronCell}>{foldArrow(!folded)}</button>
    </span> : undefined
    return <div key={agent.tabId} role="group" aria-label={children.length ? `${agent.name} and its forks` : undefined}>
      {row(agent, depth === 0, depth > 0, folded && hasActiveDescendant, forkControl, hasExpandedChildren)}
      {hasExpandedChildren && <div className="ml-2.5 mb-1 border-l border-border/55 pl-1.5">{children.map(child => tree(child, depth + 1))}</div>}
    </div>
  }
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
    const folded = isGroupFolded(foldKey)
    const members = roots.filter(agent => groupOf(agent) === name)
    const theirs = pairedTeammates.filter(agent => groupOf(agent) === name)
    const theirsClosed = pairedTheirClosed.filter(agent => groups[agent.key] === name)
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
          <button type="button" aria-expanded={!folded} onClick={() => toggleGroupFold(foldKey)} className={sidebarGroupHeaderClass}>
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
        : <button type="button" aria-expanded={!folded} onClick={() => toggleGroupFold(foldKey)} className={sidebarGroupHeaderClass}>
          <span className="min-w-0 truncate">{name}</span>
          <span className="shrink-0 font-normal tracking-normal">{count}</span>
          <span className="flex-1" />
          {folded && <FoldedMarks projectId={projectId} agents={inside} pendingDraftsFor={pendingDraftsFor} />}
          {foldArrow(!folded)}
        </button>}
      {!folded && <div role="list" aria-label={name} className="pl-2.5">
        {toolTabs.filter(tab => tab.group === name).map(tab => (
          <SidebarToolTabRow
            key={tab.id}
            tab={tab}
            active={shownToolTab?.id === tab.id}
            groupNamesList={names}
            popup={popup}
            unavailableReason={unavailableReasonForPin(tab)}
            onOpen={() => useSidebarToolTabsStore.getState().openTab(projectId, tab.id)}
          />
        ))}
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
      {toolTabs
        .filter(tab => !tab.group || !names.includes(tab.group))
        .map(tab => (
          <SidebarToolTabRow
            key={tab.id}
            tab={tab}
            active={shownToolTab?.id === tab.id}
            groupNamesList={names}
            popup={popup}
            unavailableReason={unavailableReasonForPin(tab)}
            onOpen={() => useSidebarToolTabsStore.getState().openTab(projectId, tab.id)}
          />
        ))}
      {top.map(({ id, value }, index) => {
        const prevIsGroup = index > 0 && typeof top[index - 1]?.value === 'string'
        const isGroup = typeof value === 'string'
        return <Fragment key={id}>{editable && between(id, isGroup || prevIsGroup)}{isGroup ? groupBlock(value) : tree(value)}</Fragment>
      })}
      {editable && between(null, true)}
    </>}
    {sharedRows}
    {editable && draggedGrouped && <div className={`mx-1 my-1 rounded-md border border-dashed px-2 py-2 text-center text-[11px] text-muted-foreground ${dropOn === 'out' ? 'border-primary bg-primary/10' : 'border-border'}`}
      {...dropZone('out', key => { void edit({ op: 'move', key, group: '' }) })}>Drop here to take it out of the group</div>}
    {editable && draggedParent && <div className={`mx-1 my-1 rounded-md border border-dashed px-2 py-2 text-center text-[11px] text-muted-foreground ${dropOn === 'fork-out' ? 'border-primary bg-primary/10' : 'border-border'}`}
      {...dropZone('fork-out', key => { void dropOut(key, () => undefined) })}>Drop here to move it out of {draggedParent.name}</div>}
    {editable && failed && !naming && <p role="alert" className="px-2 py-1 text-[11px] text-destructive">{failed}</p>}
    {editable && forkFailed && <p role="alert" className="px-2 py-1 text-[11px] text-destructive">{forkFailed.message}{' '}
      <button type="button" className="font-medium underline" onClick={forkFailed.retry}>Try again</button></p>}
    {/* Closed agents (no tab here) open again from this list. */}
    {closed.length > 0 && <button type="button" aria-expanded={showClosed} onClick={() => setShowClosed(value => !value)}
      className={sidebarAgentDisclosureClass}>
      <ChevronRight aria-hidden="true" className={`h-3 w-3 transition-transform ${showClosed ? 'rotate-90' : ''}`} />Closed agents ({closed.length})
    </button>}
    {showClosed && closed.map(closedRow)}
    <OwnTerminalAgents projectId={projectId} connection={connectionId} nested />
    {beforeArchive}
    <SidebarHiddenAgents count={hidden.length}
      action={!popup && (editable || loaded?.local) && <RemoveArchived key={projectId} project={projectId} rows={hidden} />} expanded={showHidden} hasActive={hidden.some(agent => 'tabId' in agent && isAgentActive(agent))} onToggle={() => setShowHidden(!showHidden)}>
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
    return <div key={agent.key} {...agentRowThemeProps(null, false)} className="group relative rounded-md">
      <AgentRowLine agentId={agent.key} projectId={projectId} name={agent.name} title={agent.purpose} workerFor={workerFor(agent)} person={agent.owner} pairJoin={agent.owner ? pairJoinForKey(agent.key) : undefined} inTeam={agent.owner ? undefined : { on: agent.inTeam, share: agent.teamShare }} state={null} onClick={() => { void agent.open(); closeDrawer(); onClosedOpened?.() }} />
    </div>
  }
}


export type NestCheck = { ok: boolean; reason?: string }
export type RowDropMode = 'before' | 'after' | 'nest' | 'refuse' | null

type TopDropSlot = {
  beforeId: string | null
  afterId: string | null
  canBefore: boolean
  canAfter: boolean
  ignoreNoopBefore: boolean
  ignoreNoopAfter: boolean
}

type LocalReorderSlot = {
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
function DropInsertionLine({ edge, indented = false, label }: { edge: 'seam' | 'top' | 'bottom'; indented?: boolean; label?: string }) {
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

function AgentRow({ projectId, editable, agent, workerFor, status, pairJoin, teamProvider, watches, pendingDrafts, active, containsActive, nested, trailing, dragging, onDrag, draggingGroup, onDragGroupEnd, topDropSlot, localReorder, onTopDropChange, onDropAtTop, popup, reordering, onSelect, person, groupMenu, canNest, onNest, canNestGroup, onNestGroup, nestTargets, onNestUnder }: { projectId: string; editable: boolean; popup: boolean; reordering: boolean; onSelect: (tabId: string) => void; agent: CrewAgentRow; workerFor?: string; status: string; pairJoin?: 'live' | 'joined' | 'offline' | 'hosting' | 'view'; teamProvider?: string; watches?: SessionActiveWatches; pendingDrafts?: SessionPendingDrafts; active: boolean; containsActive?: boolean; nested?: boolean; trailing?: ReactNode; dragging: string | null; onDrag: (key: string | null) => void; draggingGroup: string | null; onDragGroupEnd: () => void; topDropSlot?: TopDropSlot; localReorder?: LocalReorderSlot; onTopDropChange?: (next: { before: string | null } | null) => void; onDropAtTop?: (beforeId: string | null) => void; person?: string; groupMenu?: (done: () => void) => ReactNode; canNest?: (fromKey: string) => NestCheck; onNest?: (fromKey: string) => void; canNestGroup?: (groupName: string) => NestCheck; onNestGroup?: (groupName: string) => void; nestTargets?: CrewAgentRow[]; onNestUnder?: (target: CrewAgentRow) => void }) {
  const baseState = useSidebarAgentState(projectId, agent)
  const state: AgentMenuState = pendingDrafts && pendingDrafts.count > 0 ? 'waiting' : baseState
  // An idle row shows when it was last active, from the active-session list the app already holds (nothing new is read).
  const tabLastActivity = useChatStore(store => {
    const sessionId = store.chatTabs[agent.tabId]?.sessionId
    return chatSessionInfo(store, sessionId)?.last_activity
  })
  const lastActivity = tabLastActivity || agent.session?.last_activity
  // A worker's question counting down to its parent (#6139), from the same session status.
  const sessionId = useChatStore(store => store.chatTabs[agent.tabId]?.sessionId || agent.sessionId)
  const tabRuntime = useChatStore(store => chatSessionRuntime(store, sessionId))
  const effectiveRuntime = pickFresherRuntime(tabRuntime, agent.session?.runtime_state)
  const forwardAt = effectiveRuntime?.forward_at
  // Its last reply ends with a next card nobody picked yet: the row says so for any chat you can answer
  // (own chats, or a teammate chat where live pairing lets you write; hide Pick on view-only/offline rows).
  // Both Pick and the in-chat card read the same backend runtime_state.next_card (#7443).
  const canPickNext = !agent.ownerId || pairJoin === 'live' || pairJoin === 'joined'
  const nextPick = canPickNext && (Boolean(effectiveRuntime?.next_card) || effectiveRuntime?.next_card_waiting === true)
  const shownStatus = state ? '' : status
  // After a restart no session is live yet: the saved last message keeps the time (#3406).
  const lastAt = !state && !agent.asking && !shownStatus ? latestTime(lastActivity, agent.lastMessageAt) : undefined
  // The program the chat runs now: for teammate rows prefer the live Team row over stale local tab metadata (#5962).
  const tabProvider = useChatStore(store => { const meta = store.chatTabs[agent.tabId]?.metadata; return meta?.agentProfileEngine || meta?.agentProfileChatProvider })
  const provider = teamProvider || tabProvider || agent.provider
  const markUnread = useChatStore(store => store.markTabUnread)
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
      : 'hover:bg-muted'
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
  return <div ref={box} data-sidebar-agent-row={targetKey} {...agentRowThemeProps(state, active)} className={`group relative rounded-md transition-opacity ${isBeingDragged ? 'opacity-40' : ''} ${rowSurface} ${dropClass}`}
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
        <AgentRowLine agentId={agent.key || agent.sessionId || agent.tabId} projectId={projectId} name={agent.name} workerFor={workerFor} forwardAt={forwardAt} pendingDraftCount={pendingDrafts?.count} pendingDraftLabel={pendingDrafts?.label} nextPick={nextPick} person={person} inTeam={agent.ownerId ? undefined : { on: agent.inTeam, share: agent.teamShare }} setup={agent.info?.setup && { ...agent.info.setup, reach: '' }}
          place={agent.place} placeLabel={agent.placeLabel} space={agent.space} status={shownStatus} pairJoin={pairJoin} watches={watches} lastAt={lastAt} provider={provider} state={state} asking={agent.asking} active={active} containsActive={containsActive} embedded nested={nested} grip={reordering && !!dragKey} onClick={() => { closeTerminalConversation(); closeSidebarToolTab(); if (useProjectDashboardPage.getState().page) useProjectDashboardPage.getState().close(); if (useProjectWorkflowPage.getState().page) useProjectWorkflowPage.getState().close(); onSelect(agent.tabId) }} onPrefetch={agent.onPrefetch} />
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

/** Confirmation sheet for moving a single agent under another agent (#5816). */
function MoveAgentUnderDialog({ agentName, alreadyWorker, targetName, makeWorker, onMakeWorkerChange, busy, error, onCancel, onConfirm }: {
  agentName: string
  alreadyWorker: boolean
  targetName: string
  makeWorker: boolean
  onMakeWorkerChange: (checked: boolean) => void
  busy: boolean
  error?: string
  onCancel: () => void
  onConfirm: () => void
}) {
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape' && !busy) { event.preventDefault(); onCancel() }
    }
    document.addEventListener('keydown', onKeyDown)
    return () => document.removeEventListener('keydown', onKeyDown)
  }, [busy, onCancel])
  return createPortal(
    <div className="fixed inset-0 z-[100] flex items-center justify-center bg-background/70 p-4 backdrop-blur-[1px]" onMouseDown={event => { if (event.target === event.currentTarget && !busy) onCancel() }}>
      <div role="dialog" aria-modal="true" aria-label={`Move ${agentName} under ${targetName}`} data-theme-surface="dialog"
        className="w-full max-w-md max-h-[calc(100vh-2rem)] overflow-y-auto rounded-xl border border-border bg-surface-panel p-4 text-xs text-foreground shadow-xl">
        <div className="flex items-start justify-between gap-2">
          <h3 className="text-sm font-semibold text-foreground">Move {agentName} under {targetName}?</h3>
          <button type="button" aria-label="Close" disabled={busy} onClick={onCancel} className="grid h-6 w-6 shrink-0 place-items-center rounded text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"><X aria-hidden="true" className="h-3.5 w-3.5" /></button>
        </div>

        <div className="mt-3 space-y-2.5">
          <label className="flex cursor-pointer items-start gap-2.5 rounded-lg border border-border bg-background/60 p-2.5">
            <input type="checkbox" checked={makeWorker} disabled={busy} onChange={event => onMakeWorkerChange(event.target.checked)} className="mt-0.5 h-3.5 w-3.5 shrink-0 accent-primary" />
            <span className="min-w-0 space-y-0.5">
              <span className="block font-medium text-foreground">Make worker</span>
              <span className="block text-[11px] leading-snug text-muted-foreground">
                {targetName} answers its questions on turns {targetName} starts and can change its CLI, model, and effort.
              </span>
            </span>
          </label>

          {alreadyWorker && <p className="text-[11px] text-warning">{agentName} is already a worker — it will report to {targetName} instead.</p>}

          <div className="space-y-1 rounded-lg border border-border bg-muted/35 p-2.5 text-[11px] text-muted-foreground">
            <p>{targetName} will be able to delete {agentName} while it is nested under it.</p>
            {!makeWorker && !alreadyWorker && <p>Unchecked: {agentName} stays independent for sidebar organization only.</p>}
          </div>

          {error && <p role="alert" className="text-[11px] text-destructive">{error}</p>}
        </div>

        <div className="mt-4 flex items-center justify-end gap-2">
          <button type="button" disabled={busy} onClick={onCancel} className="rounded-md border border-border px-3 py-1.5 text-xs font-medium text-foreground hover:bg-muted disabled:opacity-50">Cancel</button>
          <button type="button" disabled={busy} onClick={onConfirm} className="rounded-md bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50">
            {busy ? 'Moving…' : `Move under ${targetName}`}
          </button>
        </div>
      </div>
    </div>,
    document.body,
  )
}

/** Confirmation sheet for moving a left-menu group's chats under another agent (#5784, #5816). */
function MoveGroupUnderDialog({ group, targetName, willMove, willSkip, makeWorker, onMakeWorkerChange, busy, error, onCancel, onConfirm }: {
  group: string
  targetName: string
  willMove: CrewAgentRow[]
  willSkip: { name: string; reason: string }[]
  makeWorker: boolean
  onMakeWorkerChange: (checked: boolean) => void
  busy: boolean
  error?: string
  onCancel: () => void
  onConfirm: () => void
}) {
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape' && !busy) { event.preventDefault(); onCancel() }
    }
    document.addEventListener('keydown', onKeyDown)
    return () => document.removeEventListener('keydown', onKeyDown)
  }, [busy, onCancel])
  const hasWorkers = willMove.some(agent => agent.worker)
  return createPortal(
    <div className="fixed inset-0 z-[100] flex items-center justify-center bg-background/70 p-4 backdrop-blur-[1px]" onMouseDown={event => { if (event.target === event.currentTarget && !busy) onCancel() }}>
      <div role="dialog" aria-modal="true" aria-label={`Move ${group} under ${targetName}`} data-theme-surface="dialog"
        className="w-full max-w-md max-h-[calc(100vh-2rem)] overflow-y-auto rounded-xl border border-border bg-surface-panel p-4 text-xs text-foreground shadow-xl">
        <div className="flex items-start justify-between gap-2">
          <h3 className="text-sm font-semibold text-foreground">Move {group} under {targetName}?</h3>
          <button type="button" aria-label="Close" disabled={busy} onClick={onCancel} className="grid h-6 w-6 shrink-0 place-items-center rounded text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"><X aria-hidden="true" className="h-3.5 w-3.5" /></button>
        </div>

        <div className="mt-3 space-y-2.5">
          <div>
            <p className="mb-1 text-[11px] font-medium text-muted-foreground">Will move under {targetName} ({willMove.length})</p>
            <ul className="max-h-36 space-y-1 overflow-y-auto rounded-lg border border-border bg-background/60 p-2">
              {willMove.map(agent => <li key={agent.tabId} className="flex items-center justify-between gap-2">
                <span className="min-w-0 truncate font-medium text-foreground">{agent.name}</span>
                {agent.worker && <span className="shrink-0 rounded-full bg-warning/15 px-1.5 py-0.5 text-[10px] font-medium text-warning">Worker</span>}
              </li>)}
            </ul>
            {hasWorkers && <p className="mt-1 text-[11px] text-warning">Existing workers will report to {targetName} instead.</p>}
          </div>

          <label className="flex cursor-pointer items-start gap-2.5 rounded-lg border border-border bg-background/60 p-2.5">
            <input type="checkbox" checked={makeWorker} disabled={busy} onChange={event => onMakeWorkerChange(event.target.checked)} className="mt-0.5 h-3.5 w-3.5 shrink-0 accent-primary" />
            <span className="min-w-0 space-y-0.5">
              <span className="block font-medium text-foreground">Make worker</span>
              <span className="block text-[11px] leading-snug text-muted-foreground">
                {targetName} answers their questions on turns {targetName} starts and can change their CLI, model, and effort.
              </span>
            </span>
          </label>

          {willSkip.length > 0 && <div>
            <p className="mb-1 text-[11px] font-medium text-muted-foreground">Will stay in {group} ({willSkip.length})</p>
            <ul className="max-h-28 space-y-1 overflow-y-auto rounded-lg border border-border bg-muted/40 p-2">
              {willSkip.map((item, idx) => <li key={`${item.name}:${idx}`} className="flex items-center justify-between gap-2 text-[11px]">
                <span className="min-w-0 truncate text-foreground">{item.name}</span>
                <span className="shrink-0 text-muted-foreground">{item.reason}</span>
              </li>)}
            </ul>
          </div>}

          <div className="space-y-1 rounded-lg border border-border bg-muted/35 p-2.5 text-[11px] text-muted-foreground">
            <p>{targetName} will be able to delete chats nested under it. {makeWorker ? `Moved chats will become workers under ${targetName}.` : 'Unchecked: existing worker settings won’t change.'}</p>
            <p>{willSkip.length > 0 ? `Skipped chats stay together in ${group}.` : `${group} will be removed once its chats move.`}</p>
          </div>

          {error && <p role="alert" className="text-[11px] text-destructive">{error}</p>}
        </div>

        <div className="mt-4 flex items-center justify-end gap-2">
          <button type="button" disabled={busy} onClick={onCancel} className="rounded-md border border-border px-3 py-1.5 text-xs font-medium text-foreground hover:bg-muted disabled:opacity-50">Cancel</button>
          <button type="button" disabled={busy || willMove.length === 0} onClick={onConfirm} className="rounded-md bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50">
            {busy ? 'Moving…' : `Move ${willMove.length} chat${willMove.length === 1 ? '' : 's'}`}
          </button>
        </div>
      </div>
    </div>,
    document.body,
  )
}

function sidebarPageIcon(page: SidebarPageKind) {
  const cls = 'h-3.5 w-3.5 shrink-0 text-muted-foreground'
  switch (page) {
    case 'autopilot': return <ListChecks aria-hidden="true" className={cls} />
    case 'team': return <Users aria-hidden="true" className={cls} />
    case 'workflows': return <Workflow aria-hidden="true" className={cls} />
    case 'dashboard': return <LayoutDashboard aria-hidden="true" className={cls} />
    case 'file': return <FileText aria-hidden="true" className={cls} />
  }
}

/** Pinned left-menu row (Terminal, Browser Preview, or generic Page) sitting above agent rows (#6512, #6619). */
function SidebarToolTabRow({
  tab,
  active,
  groupNamesList,
  popup,
  unavailableReason,
  onOpen,
}: {
  tab: SidebarToolTab
  active: boolean
  groupNamesList: string[]
  popup: boolean
  unavailableReason?: string | null
  onOpen: () => void
}) {
  const [menu, setMenu] = useState(false)
  const [renaming, setRenaming] = useState(false)
  const [draft, setDraft] = useState(tab.title)
  const box = useRef<HTMLDivElement>(null)

  useEffect(() => {
    if (!menu) return
    const close = (event: MouseEvent) => { if (!box.current?.contains(event.target as Node)) setMenu(false) }
    const esc = (event: KeyboardEvent) => { if (event.key === 'Escape') setMenu(false) }
    document.addEventListener('mousedown', close)
    document.addEventListener('keydown', esc)
    return () => {
      document.removeEventListener('mousedown', close)
      document.removeEventListener('keydown', esc)
    }
  }, [menu])

  const commitRename = () => {
    const trimmed = draft.trim()
    if (trimmed && trimmed !== tab.title) {
      useSidebarToolTabsStore.getState().renameTab(tab.projectId, tab.id, trimmed)
    }
    setRenaming(false)
  }

  const isTerminal = tab.kind === 'terminal'
  const isPreview = tab.kind === 'preview'
  const isPage = tab.kind === 'page'
  const unavailable = Boolean(unavailableReason)
  const metaLabel = isPreview ? (tab.mode === 'localhost' ? 'local' : 'web') : undefined
  const titleHint = unavailableReason
    ? `${tab.title} · ${unavailableReason}`
    : isTerminal
      ? `${tab.title} · Terminal`
      : isPreview
        ? `${tab.title} · ${tab.url}`
        : tab.ref
          ? `${tab.title} · ${tab.ref}`
          : tab.title

  if (renaming) {
    return (
      <form
        className="flex items-center gap-1 px-1 py-0.5"
        onSubmit={event => { event.preventDefault(); commitRename() }}
      >
        <input
          autoFocus
          value={draft}
          aria-label={`Rename ${tab.title}`}
          onChange={e => setDraft(e.target.value)}
          onBlur={commitRename}
          onKeyDown={e => { if (e.key === 'Escape') { e.preventDefault(); setDraft(tab.title); setRenaming(false) } }}
          className={nameInput}
        />
      </form>
    )
  }

  return (
    <div
      ref={box}
      role="listitem"
      data-testid={isPage ? `sidebar-tool-tab-page-${tab.page}` : `sidebar-tool-tab-${tab.kind}`}
      data-tool-tab-id={tab.id}
      data-pin-unavailable={unavailable ? 'true' : undefined}
      className={`group relative rounded-md ${active ? sidebarSelectedRowClass : 'hover:bg-muted'}`}
    >
      <div className="flex min-w-0 items-center">
        <button
          type="button"
          title={titleHint}
          aria-current={active ? 'page' : undefined}
          onClick={onOpen}
          className="flex h-[30px] max-md:min-h-10 min-w-0 flex-1 items-center gap-2 rounded-md px-2 text-left text-[12.5px] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          {isTerminal ? (
            <TerminalIcon aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
          ) : isPreview ? (
            <Globe aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
          ) : (
            sidebarPageIcon(tab.page)
          )}
          <span
            className={`min-w-0 flex-1 truncate ${
              unavailable
                ? 'text-muted-foreground/80'
                : active
                  ? 'font-medium text-foreground'
                  : 'text-foreground/90'
            }`}
          >
            {tab.title}
          </span>
          {metaLabel && !unavailable && (
            <span className="shrink-0 font-mono text-[10px] text-muted-foreground/80 group-hover:hidden">
              {metaLabel}
            </span>
          )}
        </button>
        {unavailable ? (
          <button
            type="button"
            data-testid={`sidebar-pin-quick-unpin-${tab.id}`}
            title={`Unpin ${tab.title}`}
            aria-label={`Unpin ${tab.title}`}
            onClick={() => useSidebarToolTabsStore.getState().removeTab(tab.projectId, tab.id)}
            className="mr-1 shrink-0 rounded px-1.5 py-0.5 text-[11px] font-medium text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            Unpin
          </button>
        ) : (
          <button
            type="button"
            aria-label={`More for ${tab.title}`}
            aria-expanded={menu}
            onClick={() => setMenu(v => !v)}
            className={`absolute right-1 ${popup ? 'top-0.5' : 'top-1/2 -translate-y-1/2'} h-6 w-6 place-items-center rounded text-muted-foreground hover:bg-muted hover:text-foreground max-md:h-9 max-md:w-9 ${menu ? 'grid' : 'hidden group-hover:grid group-focus-within:grid max-md:grid [@media(hover:none)]:grid'}`}
          >
            <MoreHorizontal aria-hidden="true" className="h-3.5 w-3.5" />
          </button>
        )}
      </div>
      {menu && !unavailable && (
        <div
          role="menu"
          aria-label={`Options for ${tab.title}`}
          className={`${popup ? 'relative mx-1 my-1' : 'absolute right-0 top-full z-50 mt-1 w-48'} rounded-xl border border-border bg-popover p-1 shadow-lg`}
        >
          <button
            type="button"
            role="menuitem"
            className={menuItem}
            onClick={() => { setMenu(false); setDraft(tab.title); setRenaming(true) }}
          >
            <span>Rename</span>
          </button>
          {groupNamesList.length > 0 && (
            <div className="my-0.5 border-y border-border py-0.5">
              {tab.group && (
                <button
                  type="button"
                  role="menuitem"
                  className={menuItem}
                  onClick={() => {
                    useSidebarToolTabsStore.getState().moveTabToGroup(tab.projectId, tab.id, null)
                    setMenu(false)
                  }}
                >
                  <span>Move out of {tab.group}</span>
                </button>
              )}
              {groupNamesList.filter(g => g !== tab.group).map(groupName => (
                <button
                  key={groupName}
                  type="button"
                  role="menuitem"
                  className={menuItem}
                  onClick={() => {
                    useSidebarToolTabsStore.getState().moveTabToGroup(tab.projectId, tab.id, groupName)
                    setMenu(false)
                  }}
                >
                  <span className="truncate">Move to {groupName}</span>
                </button>
              ))}
            </div>
          )}
          {!isPage && (
            <button
              type="button"
              role="menuitem"
              className={menuItem}
              onClick={() => {
                setMenu(false)
                window.dispatchEvent(new CustomEvent('agentworks:move-tool-tab-to-right', {
                  detail: { projectId: tab.projectId, tabId: tab.id, kind: tab.kind },
                }))
              }}
            >
              <PanelRight aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
              <span>Move to right pane</span>
            </button>
          )}
          <div className="my-0.5 border-t border-border" />
          <button
            type="button"
            role="menuitem"
            className={menuItem}
            onClick={() => {
              setMenu(false)
              useSidebarToolTabsStore.getState().removeTab(tab.projectId, tab.id)
            }}
          >
            <PinOff aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
            <span>Unpin</span>
          </button>
        </div>
      )}
    </div>
  )
}
