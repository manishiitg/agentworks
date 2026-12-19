import { teamRoster, pairedPeer, isOnlineProjectBuilderRead } from '../../products/work/teamRoster'
import { useFolds, useProjectDisclosure, sidebarPreferenceScope, type SidebarPreferenceScope } from './useProjectDisclosure'
import { OwnTerminalAgents } from '../../products/work/OwnTerminalAgents'
import { RemoveArchived } from '../chat/ArchivedRemovalDialog'
import { Fragment, useEffect, useMemo, useRef, useState, type DragEvent, type ReactNode } from 'react'
import { ChevronRight, MoreHorizontal, PinOff } from 'lucide-react'
import { Avatar, type AvatarFields } from '../ui/Avatar'
import { useAuthStore } from '../../stores/useAuthStore'
import {
  formatRemainingMinutes,
  isDirectAskAgentShown,
  isPairExpired,
  isUnifiedShareEnabled,
  launchDirectAskAgent,
  pairExpiresAtFor,
  resolveSharedPinScope,
  TEAMMATE_ACCESS_LABEL,
  teammateAccessLevel,
  useSharedAgentPins,
  type PinnedAskAgent,
  type TeammateAccessLevel,
} from '../../products/work/sharedAgentPins'
import { useCrewAgentsStore, type CrewAgentRow, type CrewClosedAgent } from '../chat/AgentCard'
import { ownerShortName } from '../chat/chatTabName'
import { agentTeamShareFromRow } from '../chat/AgentInTeamMark'
import { useChatStore } from '../../stores/useChatStore'
import { useShallow } from 'zustand/react/shallow'
import { openAgentTab } from '../../utils/openAgentTab'
import { agentSetupForTab, teamAgentFor, teamAgentForTab, useTeamTab } from '../../products/work/teamApi'
import { openTeammateAgent } from '../../products/work/openTeammateAgent'
import { closeTerminalConversation, openTerminalConversation, useShownTerminalConversation } from '../../products/work/terminalConversationSelection'
import { useProjectDashboardPage } from '../../products/work/projectDashboardOpen'
import { useProjectWorkflowPage } from '../../products/work/projectWorkflowOpen'
import { closeSidebarToolTab, useProjectSidebarToolTabs, useShownSidebarToolTab, useSidebarToolTabsStore, type SidebarToolTab } from '../../products/work/sidebarToolTabs'
import { sidebarPageUnavailableReason, useSidebarPageRegistrations } from '../../products/work/sidebarPageRegistry'
import { useDeveloperMode } from '../../products/work/useDeveloperTools'
import { groupNames, useAgentGroups, useAgentGroupsStore } from './agentGroups'
import { moveSidebarRow, sidebarAgentId, sidebarGroupId, sidebarRowsInOrder, useSidebarAgentOrder } from './sidebarAgentOrder'
import { menuItem, nameInput, sidebarAgentDisclosureClass, sidebarAgentListClass, sidebarAgentRowClass, sidebarContainsActiveRowClass, sidebarGroupHeaderClass, sidebarHoverRowClass, sidebarRowRadiusClass, sidebarSelectedRowClass } from './sidebarAgentLayout'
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

const EMPTY_CREW_AGENTS: CrewAgentRow[] = []
const EMPTY_CREW_CLOSED: CrewClosedAgent[] = []

/** One agent list for every project in the left menu (open or not): groups, fork trees, marks and disclosures stay identical when switching projects (#5744). */
export function SidebarCrewAgents({ projectId, selected, popup = false, reordering = false, onSelect, onClosedOpened, loaded, preferences = sidebarPreferenceScope(loaded?.connectionId), beforeArchive, sharedKeys, sharedRows }: { sharedKeys?: ReadonlySet<string>; sharedRows?: ReactNode; beforeArchive?: ReactNode; projectId: string; selected?: boolean; popup?: boolean; reordering?: boolean; onSelect?: (tabId: string) => void; onClosedOpened?: () => void; preferences?: SidebarPreferenceScope; loaded?: SidebarLoadedAgents }) {
  const crew = useCrewAgentsStore(useShallow(state => (
    loaded
      ? { projectId: null as string | null, agents: EMPTY_CREW_AGENTS, closed: EMPTY_CREW_CLOSED }
      : { projectId: state.projectId, agents: state.agents, closed: state.closed }
  )))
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
  const pinScope = resolveSharedPinScope({
    viewer: pinViewer,
    server: pinServer,
    project: projectId,
    machine: teamState?.target?.sshConnection,
    folder: teamState?.target?.folderId,
  })
  const { pins: pinnedSharedAgents, unpin: unpinSharedAgent, reconcile: reconcilePins } = useSharedAgentPins(unifiedShare ? pinScope : undefined)
  // Refresh countdown pills and reconcile expired temporary full-chat pins live (#8903, #9006).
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

  type LivePinnedEntry = {
    id: string
    name: string
    access: TeammateAccessLevel
    address: string
    watchKey?: string
    projectTab?: string
    terminal?: boolean
    pairExpiresAt?: string
    coOwnerRead?: boolean
    ownerId?: string
    ownerName: string
    avatarUrl?: string
    avatarColor?: string
    avatarIcon?: string
    purpose?: string
    examples?: string[]
    questionsOnly?: boolean
    online?: boolean
    place?: string
    machineName?: string
    machineKind?: string
    connection?: string
    pinPayload: PinnedAskAgent
  }

  // Build live lookup of every currently accessible teammate agent (Ask, View only, Read & reply,
  // including full-chat-only, dual-access, named AskPeople, non-builder project agents, and inherited Co-owner rows).
  const livePinEntries = useMemo(() => {
    const byKey = new Map<string, LivePinnedEntry>()
    const allLiveIds = new Set<string>()
    const updates = new Map<string, Partial<PinnedAskAgent>>()
    if (!unifiedShare || !team || teamState?.error) return { byKey, allLiveIds, updates }
    const conn = teamState?.target?.connection || connectionId
    const folderIdentity = teamState?.target?.folderId
    const register = (entry: LivePinnedEntry) => {
      const keys = [entry.id, entry.watchKey, entry.address, entry.projectTab].filter((k): k is string => Boolean(k))
      for (const k of keys) {
        allLiveIds.add(k)
        if (!byKey.has(k)) byKey.set(k, entry)
        updates.set(k, entry.pinPayload)
      }
    }
    for (const item of team.agents || []) {
      if (item.mine) continue
      const id = item.id || item.key
      if (!id) continue
      const reach = teamIndex.reachable.get(id)
      if (reach?.worker) continue
      const watchKey = item.watch_key || item.key
      const coOwnerRead = isOnlineProjectBuilderRead({
        view: team,
        projectId,
        key: watchKey,
        ownerId: item.owner_id,
        place: item.place,
        onlineProject: item.online_project,
      })
      const access = teammateAccessLevel(
        {
          ...item,
          address: reach?.address || item.address,
          projectTab: reach?.project_tab,
          chat_readable: reach?.chat_readable || item.chat_invited || item.can_pair_write || coOwnerRead,
          co_owner_read: coOwnerRead || undefined,
        },
        now,
      )
      if (!access) continue
      const person = team.people?.find(p => p.user_id === item.owner_id)
      const ownerName = ownerShortName(person?.name || item.owner_name || reach?.person || 'Teammate')
      const expiresAt = access !== 'ask' ? pairExpiresAtFor(item) : undefined
      const activeExpiry = expiresAt && !isPairExpired(expiresAt, now) ? expiresAt : undefined
      const address = reach?.address || item.address || ''
      const resolvedWatchKey = watchKey || (!address && !reach?.project_tab && item.kind !== 'terminal' ? id : undefined)
      const pinPayload: PinnedAskAgent = {
        id,
        address,
        name: item.name,
        ...(resolvedWatchKey ? { watchKey: resolvedWatchKey } : {}),
        ...(reach?.project_tab ? { projectTab: reach.project_tab } : {}),
        ...(item.kind === 'terminal' ? { terminal: true } : {}),
        access,
        pairExpiresAt: activeExpiry,
        ...(coOwnerRead ? { coOwnerRead: true } : {}),
        ownerId: item.owner_id,
        ownerName,
        avatarUrl: person?.avatar_url || item.avatar_url,
        avatarColor: person?.avatar_color || item.avatar_color,
        avatarIcon: person?.avatar_icon || item.avatar_icon,
        purpose: item.purpose,
        examples: item.examples,
        questionsOnly: item.questions_only,
        online: reach?.online ?? item.online,
        place: item.place || reach?.place,
        machineName: reach?.machine_name || item.machine_name,
        machineKind: reach?.machine_kind || item.machine_kind,
        folderIdentity,
        projectId,
        connection: conn,
        source: 'team',
      }
      register({
        id,
        name: item.name,
        access,
        address,
        watchKey: resolvedWatchKey,
        projectTab: reach?.project_tab,
        terminal: item.kind === 'terminal',
        pairExpiresAt: activeExpiry,
        coOwnerRead: coOwnerRead || undefined,
        ownerId: item.owner_id,
        ownerName,
        avatarUrl: pinPayload.avatarUrl,
        avatarColor: pinPayload.avatarColor,
        avatarIcon: pinPayload.avatarIcon,
        purpose: item.purpose,
        examples: item.examples,
        questionsOnly: item.questions_only,
        online: pinPayload.online,
        place: pinPayload.place,
        machineName: pinPayload.machineName,
        machineKind: pinPayload.machineKind,
        connection: conn,
        pinPayload,
      })
    }
    // Reachable rows not yet mirrored in team.agents (e.g., non-builder online project agents with project_tab).
    for (const reach of teamIndex.reachable.values()) {
      if (reach.worker || !reach.agent_id || byKey.has(reach.agent_id)) continue
      const access = teammateAccessLevel(
        {
          mine: false,
          address: reach.address,
          projectTab: reach.project_tab,
          chat_readable: reach.chat_readable,
        },
        now,
      )
      if (!access) continue
      const person = reach.person_id ? team.people?.find(p => p.user_id === reach.person_id) : undefined
      const ownerName = ownerShortName(person?.name || reach.person || 'Teammate')
      const pinPayload: PinnedAskAgent = {
        id: reach.agent_id,
        address: reach.address || '',
        name: reach.name,
        ...(reach.project_tab ? { projectTab: reach.project_tab } : {}),
        ...(reach.terminal ? { terminal: true } : {}),
        access,
        ownerId: reach.person_id,
        ownerName,
        avatarUrl: person?.avatar_url || reach.avatar_url,
        avatarColor: person?.avatar_color || reach.avatar_color,
        avatarIcon: person?.avatar_icon || reach.avatar_icon,
        purpose: reach.purpose,
        examples: reach.examples,
        online: reach.online,
        place: reach.place,
        machineName: reach.machine_name,
        machineKind: reach.machine_kind,
        folderIdentity,
        projectId,
        connection: conn,
        source: 'team',
      }
      register({
        id: reach.agent_id,
        name: reach.name,
        access,
        address: reach.address || '',
        projectTab: reach.project_tab,
        terminal: reach.terminal,
        ownerId: reach.person_id,
        ownerName,
        avatarUrl: pinPayload.avatarUrl,
        avatarColor: pinPayload.avatarColor,
        avatarIcon: pinPayload.avatarIcon,
        purpose: reach.purpose,
        examples: reach.examples,
        online: reach.online,
        place: reach.place,
        machineName: reach.machine_name,
        machineKind: reach.machine_kind,
        connection: conn,
        pinPayload,
      })
    }
    // Inherited online project Co-owner readable chats from live/loaded store (strictly gated on isOnlineProjectBuilderRead).
    const addInherited = (item: { key?: string; name: string; ownerId?: string; owner?: string; place?: string; coOwnerRead?: boolean; purpose?: string }) => {
      if (!item.ownerId || !item.key || byKey.has(item.key)) return
      if (!isOnlineProjectBuilderRead({ view: team, projectId, key: item.key, ownerId: item.ownerId, place: item.place, rowCoOwnerRead: item.coOwnerRead })) return
      const person = team.people?.find(p => p.user_id === item.ownerId)
      const ownerName = ownerShortName(person?.name || item.owner || 'Teammate')
      const pinPayload: PinnedAskAgent = {
        id: item.key,
        address: '',
        watchKey: item.key,
        name: item.name,
        access: 'view',
        coOwnerRead: true,
        ownerId: item.ownerId,
        ownerName,
        avatarUrl: person?.avatar_url,
        avatarColor: person?.avatar_color,
        avatarIcon: person?.avatar_icon,
        purpose: item.purpose,
        online: true,
        place: item.place || 'server',
        folderIdentity,
        projectId,
        connection: conn,
        source: 'team',
      }
      register({
        id: item.key,
        name: item.name,
        access: 'view',
        address: '',
        watchKey: item.key,
        coOwnerRead: true,
        ownerId: item.ownerId,
        ownerName,
        avatarUrl: person?.avatar_url,
        avatarColor: person?.avatar_color,
        avatarIcon: person?.avatar_icon,
        purpose: item.purpose,
        online: true,
        place: item.place || 'server',
        connection: conn,
        pinPayload,
      })
    }
    for (const a of rawAgents) addInherited({ ...a, purpose: a.info?.purpose })
    for (const c of closedSource) addInherited(c)
    return { byKey, allLiveIds, updates }
  }, [unifiedShare, team, teamState?.error, teamState?.target?.connection, teamState?.target?.folderId, connectionId, projectId, teamIndex, rawAgents, closedSource, now])

  // Keep project-scoped pinned agents reconciled with live server access, expiry fallback, and revocations (#9006).
  const liveReconcileSummary = useMemo(() => {
    if (!unifiedShare || !team || teamState?.error) return ''
    return Array.from(new Map(Array.from(livePinEntries.byKey.values()).map(e => [e.id, e])).values())
      .map(e => `${e.id}|${e.watchKey || ''}|${e.address}|${e.projectTab || ''}|${e.access}|${e.pairExpiresAt || ''}|${e.name}|${e.ownerName}|${e.online ? 1 : 0}|${e.purpose || ''}|${e.coOwnerRead ? 1 : 0}`)
      .sort()
      .join('\n')
  }, [unifiedShare, team, teamState?.error, livePinEntries])

  const keepUnloadedInheritedPin = (pin: PinnedAskAgent): boolean => {
    if (!pin.coOwnerRead || !team) return false
    const admitted = Boolean(pin.ownerId && team.co_owner_read_ids?.includes(pin.ownerId))
    return admitted && editable && crew.projectId !== projectId
  }

  useEffect(() => {
    if (!unifiedShare || !team || teamState?.error) return
    reconcilePins(livePinEntries.allLiveIds, {
      updates: livePinEntries.updates,
      source: 'team',
      keep: keepUnloadedInheritedPin,
    })
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [unifiedShare, Boolean(team), Boolean(teamState?.error), pinScope.viewer, pinScope.server, pinScope.project, pinScope.machine, pinScope.folder, liveReconcileSummary, crew.projectId, editable, reconcilePins])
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
  const resolveLivePin = (pin: PinnedAskAgent): LivePinnedEntry | undefined =>
    livePinEntries.byKey.get(pin.id) ??
    (pin.watchKey ? livePinEntries.byKey.get(pin.watchKey) : undefined) ??
    (pin.address ? livePinEntries.byKey.get(pin.address) : undefined) ??
    (pin.projectTab ? livePinEntries.byKey.get(pin.projectTab) : undefined)

  // Under unifiedShare (#9006), only explicitly pinned teammate rows appear in the left menu.
  // Filter against live access synchronously so revoked/expired pins never flash before reconcile runs.
  const visiblePinnedRows = unifiedShare
    ? pinnedSharedAgents.filter(pin => {
        if (!team || Boolean(teamState?.error) || pin.source === 'org') return true
        return Boolean(resolveLivePin(pin)) || keepUnloadedInheritedPin(pin)
      })
    : []
  const hasPinnedTeammates = unifiedShare && visiblePinnedRows.length > 0
  // The roster can be incomplete. An absent row does not tell us that sharing
  // changed; keep the saved group so the row can reappear with the next list.
  // Under unifiedShare (#9006), receiving a share never populates the left menu; render only when own chats or explicit pins exist.
  if (editable && (crew.projectId !== projectId || !crew.agents.length) && !hasPinnedTeammates) return <><OwnTerminalAgents projectId={projectId} />{!unifiedShare && sharedRows}{beforeArchive}</>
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
  // Moving an agent under another opens a confirmation sheet; a nested agent is always a worker (owner, 18 Dec).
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
          <button type="button" data-theme-row="group" aria-expanded={!folded} onClick={() => toggleFold(foldKey)} className={sidebarGroupHeaderClass}>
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
        : <button type="button" data-theme-row="group" aria-expanded={!folded} onClick={() => toggleFold(foldKey)} className={sidebarGroupHeaderClass}>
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
      {toolTabs.filter(tab => !tab.group || !names.includes(tab.group)).map(toolRow)}
      {top.map(({ id, value }, index) => {
        const prevIsGroup = index > 0 && typeof top[index - 1]?.value === 'string'
        const isGroup = typeof value === 'string'
        return <Fragment key={id}>{editable && between(id, isGroup || prevIsGroup)}{isGroup ? groupBlock(value) : tree(value)}</Fragment>
      })}
      {editable && between(null, true)}
    </>}
    {/* Under unifiedShare (#9006), explicit pins sit in the same normal list without a Shared with you heading. */}
    {visiblePinnedRows.map(pin => {
      const live = resolveLivePin(pin)
      const access: TeammateAccessLevel = live?.access || pin.access || 'ask'
      const accessLabel = TEAMMATE_ACCESS_LABEL[access]
      const name = live?.name || pin.name
      const ownerLabel = live?.ownerName || pin.ownerName || 'Teammate'
      const watchKey = live?.watchKey || pin.watchKey
      const projectTab = live?.projectTab || pin.projectTab
      const isTerminal = Boolean(live?.terminal || pin.terminal)
      const expiresAt = access !== 'ask' ? (live?.pairExpiresAt ?? pin.pairExpiresAt) : undefined
      const timer = formatRemainingMinutes(expiresAt, now)
      const matchedLive = watchKey
        ? pairedTeammates.find(a => a.key === watchKey || (a.ownerId && teammateKeys[a.tabId] === watchKey))
        : undefined
      const matchedClosed = watchKey ? pairedTheirClosed.find(a => a.key === watchKey) : undefined
      const active =
        access === 'ask'
          ? isDirectAskAgentShown(shownTerminal, live?.id || pin.id)
          : projectTab
            ? Boolean(shownTerminal?.kind === 'project' && shownTerminal.agent.id === projectTab)
            : isTerminal
              ? Boolean(shownTerminal?.kind === 'terminal' && shownTerminal.agent.id === (live?.id || pin.id))
              : matchedLive
                ? isAgentActive(matchedLive)
                : Boolean(isSelectedProject && !nativeShown && !shownToolTab && !workflowPageOpen && !appPageOpen && watchKey && activeTab.key === watchKey)
      const pinTarget = teamState?.target || { project: pin.projectId || projectId, connection: pin.connection || connectionId }
      const avatarUrl = live?.avatarUrl || pin.avatarUrl
      const avatarColor = live?.avatarColor || pin.avatarColor
      const avatarIcon = live?.avatarIcon || pin.avatarIcon
      const avatarConn = live?.connection || pin.connection || connectionId
      const online = live?.online ?? pin.online
      const purpose = live?.purpose ?? pin.purpose
      const title = [
        `${name} · ${ownerLabel}`,
        access === 'ask' ? 'Ask only · Chat history is private' : accessLabel,
        timer ? `${timer} left` : '',
        purpose,
      ].filter(Boolean).join('\n')
      return <div key={`pin:${pin.id}`} data-testid="sidebar-pinned-agent" data-id={pin.id} data-access={access} className={`group relative flex min-w-0 items-center ${sidebarRowRadiusClass} ${active ? sidebarSelectedRowClass : sidebarHoverRowClass}`}>
        <button
          type="button"
          role="listitem"
          aria-current={active ? 'page' : undefined}
          title={title}
          onClick={() => {
            closeSidebarToolTab()
            if (useProjectDashboardPage.getState().page) useProjectDashboardPage.getState().close()
            if (useProjectWorkflowPage.getState().page) useProjectWorkflowPage.getState().close()
            if (access === 'ask') {
              launchDirectAskAgent(projectId, pinTarget, live?.pinPayload || pin)
            } else if (projectTab) {
              openTerminalConversation(projectId, pinTarget, { id: projectTab, name }, false, 'project')
            } else if (isTerminal) {
              openTerminalConversation(projectId, pinTarget, { id: live?.id || pin.id, name }, false)
            } else {
              closeTerminalConversation()
              if (matchedLive?.onOpen) {
                matchedLive.onOpen()
              } else if (matchedClosed) {
                void matchedClosed.open()
                onClosedOpened?.()
              } else if (watchKey) {
                openTeammateAgent(projectId, watchKey, live?.ownerId || pin.ownerId)
              }
            }
            closeDrawer()
          }}
          className={`min-w-0 flex-1 ${sidebarAgentRowClass} gap-2 pr-7 focus:outline-none focus-visible:ring-2 focus-visible:ring-ring ${active ? 'font-medium text-foreground' : 'text-foreground/90 group-hover:text-foreground'}`}
        >
          <Avatar name={ownerLabel} avatar_url={avatarUrl} avatar_color={avatarColor} avatar_icon={avatarIcon} connection={avatarConn} className="h-4 w-4 shrink-0 rounded-full text-[8px]" />
          <span className="block min-w-0 truncate">{name}</span>
          <span className="flex-1" />
          <span className="shrink-0 rounded-full border border-border/80 bg-muted/40 px-1.5 py-0.5 text-[10px] font-medium leading-none text-muted-foreground">{accessLabel}</span>
          {timer && <span data-testid="sidebar-pair-timer" className="shrink-0 rounded-full border border-border/80 bg-muted/40 px-1.5 py-0.5 text-[10px] font-medium leading-none tabular-nums text-muted-foreground">⏱ {timer}</span>}
          {online && <span aria-label="Online" className="h-1.5 w-1.5 shrink-0 rounded-full bg-success" />}
        </button>
        <button
          type="button"
          aria-label={`Unpin ${name}`}
          title="Unpin from left menu"
          onClick={event => { event.stopPropagation(); unpinSharedAgent(pin.id) }}
          className="absolute right-1 top-1/2 hidden h-6 w-6 -translate-y-1/2 place-items-center rounded text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:grid focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring group-hover:grid group-focus-within:grid max-md:grid"
        >
          <PinOff aria-hidden="true" className="h-3 w-3" />
        </button>
      </div>
    })}
    {!unifiedShare && sharedRows}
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
