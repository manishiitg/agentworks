import { sidebarCode, sidebarEvent } from './sidebarEvent'
import { sidebarProjectShortcuts } from '../../utils/sidebarProjectOrder'
import { useProductSurfaceStore } from '../../stores/useProductSurfaceStore'
import { useLiveRefetch } from '../../hooks/useLiveRefetch'
import { useProjectMenuHistoryStore, connectedWorkHistoryScope } from '../../stores/useProjectMenuHistoryStore'
import { connectedProjectKey } from '../../utils/connectedWorkPresentation'
import { isCaptureMode } from '../../utils/captureMode'
import { isChatIdentityCurrent } from '../../utils/chatIdentity'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'
import { useEffect } from 'react'
import { connectedLocations, hasDesktopConnections, useConnectedWorkPolling, useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import type { DesktopConnection, DesktopProject } from '../../services/desktopConnections'
import { type CrewLocationFields } from './macCrews'
import { useChatStore } from '../../stores/useChatStore'
import { useMenuFilter } from './ProjectFilter'
import { collectSidebarMenuProjects, isOpenSidebarProject } from './sidebarMenuProjects'

/** Wire DesktopProject plus navigation/Mac-relay fields and client-only selected state. */
export type SidebarProject = DesktopProject & CrewLocationFields & { selected?: boolean; shared_agents?: number }

function useWorkHistory(historyScope: string) {
  const pinned = useProjectMenuHistoryStore(state => state.pinned[historyScope])
  const recent = useProjectMenuHistoryStore(state => state.recent[historyScope])
  const sections = useProjectMenuHistoryStore(state => state.sections[historyScope])
  const setPinned = useProjectMenuHistoryStore(state => state.setPinned)
  const movePinned = useProjectMenuHistoryStore(state => state.movePinned)
  const createSection = useProjectMenuHistoryStore(state => state.createSection)
  const renameSection = useProjectMenuHistoryStore(state => state.renameSection)
  const deleteSection = useProjectMenuHistoryStore(state => state.deleteSection)
  const toggleSectionCollapsed = useProjectMenuHistoryStore(state => state.toggleSectionCollapsed)
  const moveSection = useProjectMenuHistoryStore(state => state.moveSection)
  const assignProjectToSection = useProjectMenuHistoryStore(state => state.assignProjectToSection)
  return {
    pinned,
    recent,
    sections,
    canPin: Boolean(historyScope),
    movePinned: (key: string, target: string) => movePinned(historyScope, key, target),
    setPinned: (key: string, value: boolean) => setPinned(historyScope, key, value),
    createSection: (name: string) => createSection(historyScope, name),
    renameSection: (sectionId: string, name: string) => renameSection(historyScope, sectionId, name),
    deleteSection: (sectionId: string) => deleteSection(historyScope, sectionId),
    toggleSectionCollapsed: (sectionId: string) => toggleSectionCollapsed(historyScope, sectionId),
    moveSection: (sectionId: string, offset: -1 | 1) => moveSection(historyScope, sectionId, offset),
    assignProjectToSection: (key: string, sectionId: string | null) => assignProjectToSection(historyScope, key, sectionId),
  }
}

export type SidebarInventory = ReturnType<typeof useSidebarInventory>

/** Both surfaces use the same admitted projects, activity and history. */
export function useSidebarInventory(account: string, projects: SidebarProject[], directory = false) {
  const desktop = hasDesktopConnections()
  const active = getRawActiveWorkspaceId()
  const state = useConnectedWorkStore()
  useConnectedWorkPolling(desktop)
  // A teammate starting or stopping work on another network reaches this Mac as a note, then a sessions notice: read
  // the networks' lists again then, not only on the minute. The store reuses a read from the last 30 s: with many
  // local agents, sessions notices arrive constantly and each full read costs the server seconds.
  useLiveRefetch(() => { void useConnectedWorkStore.getState().refresh() }, { kinds: ['sessions'], fallbackMs: 0, safetyMs: 0, minIntervalMs: 5_000, enabled: desktop && !directory })
  const current = desktop && isChatIdentityCurrent(state.identity)
  const connections: DesktopConnection[] = desktop ? connectedLocations(state) : [{ id: active, name: '', server: '' }]
  const inventory = current ? state.inventory : {}
  const directoryError = desktop && current ? state.error : ''
  const historyScope = connectedWorkHistoryScope(account)
  const history = useWorkHistory(historyScope)
  const { pinned, recent, sections } = history
  const activeSessions = useChatStore(state => state.activeSessionsCache)
  const { error: filterError } = useMenuFilter(Boolean(directory))
  // A server project shows a cloud after its name; hovering says where it runs and the person's role (#4331).
  const unreachable = (connection: DesktopConnection) => connection.id !== 'local' && connection.id !== active && Boolean(inventory[connection.id]) && inventory[connection.id]?.status !== 'connected'
  const serverLineFor = (project: SidebarProject, connection: DesktopConnection) => {
    const server = connection.name || 'the server'
    if (unreachable(connection)) return inventory[connection.id]?.status === 'sign_in' ? `Runs on ${server} · sign in to it again on the Servers page` : `Runs on ${server} · can't reach it right now`
    const role = { owner: 'you own it', co_owner: 'you are a co-owner', user: 'you are a User' }[project.role || ''] || (project.owned_by_caller ? 'you own it' : '')
    return `Runs on ${server}${role ? ` · ${role}` : ''}`
  }
  // The open project: this window's selected one, or a project on another connection opened in place (#3383).
  const selectedWorkProjectId = useProductSurfaceStore(state => state.selectedWorkProjectId)
  const isOpenProject = (project: SidebarProject & { connection: { id: string } }) =>
    isOpenSidebarProject(project, active, selectedWorkProjectId)
  // Someone else's project you only use is left out, except while it is open, so its chats stay in reach (#5012).
  // In screenshot capture mode (?capture=1), show only the currently open project so other project names never leak.
  const captureMode = isCaptureMode()
  const rows = collectSidebarMenuProjects({
    activeConnectionId: active,
    activeProjects: projects,
    connections,
    inventory,
    onlinePlaces: current ? state.onlinePlaces : [],
    selectedWorkProjectId,
    captureMode,
    includeListedElsewhere: Boolean(directory),
  })
  const keyFor = (project: typeof rows[number]) => connectedProjectKey(project.connection.id, project.kind, project.id)
  const sectionList = sections ?? []
  const sectionedKeys = new Set(sectionList.flatMap(sec => sec.items))
  const sectionByProjectKey = new Map<string, string>()
  for (const sec of sectionList) {
    for (const itemKey of sec.items) sectionByProjectKey.set(itemKey, sec.id)
  }
  const sectionMenuOptions = sectionList.map(sec => ({ id: sec.id, name: sec.name }))
  const rowsByKey = new Map(rows.map(row => [keyFor(row), row]))
  const resolvedSections = sectionList
    .map(sec => ({
      ...sec,
      projects: sec.items.flatMap(itemKey => {
        const row = rowsByKey.get(itemKey)
        return row ? [row] : []
      }),
    }))
    .filter(sec => !captureMode || sec.projects.length > 0)
  const { pinnedRows, recentRows } = sidebarProjectShortcuts(rows, keyFor, pinned ?? [], recent ?? [], isOpenProject, sectionedKeys)
  // WorkspaceProjectsProvider records local visits. An SSH or online project
  // opened in this window belongs to its own inventory, not the local list.
  const openRow = rows.find(isOpenProject)
  const remoteVisit = !directory && !captureMode && openRow && openRow.connection.id !== active
    ? keyFor(openRow) : undefined
  useEffect(() => {
    if (remoteVisit && historyScope) useProjectMenuHistoryStore.getState().visit(historyScope, remoteVisit)
  }, [historyScope, remoteVisit])
  // #8589: preview admitted rows without recording visits or pins. Even an
  // empty saved pin list is a choice (e.g. after removing the last pin).
  const starterRows = desktop && !directory && !captureMode && historyScope &&
    pinned === undefined && recent === undefined && sections === undefined && !openRow
    ? rows.slice(0, 8) : []
  const recentKeys = recentRows.map(keyFor).join(',')
  const latest = recentRows[0]
  useEffect(() => {
    if (!directory && !captureMode && historyScope) {
      sidebarEvent(`recent=${recentRows.length},pinned=${pinnedRows.length},starter=${starterRows.length},order=${sidebarCode(recentKeys)}`, latest?.id, latest?.connection.id)
    }
  }, [directory, captureMode, historyScope, recentKeys, starterRows.length, recentRows.length, pinnedRows.length, latest?.id, latest?.connection.id])
  const pinnedKeys = new Set(pinned ?? [])

  return {
    active, desktop, connections, inventory, directoryError, filterError,
    activeSessions, activity: current ? state.activity : undefined, refresh: state.refresh,
    rows, keyFor, rowsByKey, isOpenProject, openRow, serverLineFor, unreachable,
    historyScope, history, pinnedKeys, pinnedRows, recentRows, starterRows,
    sectionMenuOptions, sectionByProjectKey, sectionedKeys, resolvedSections,
  }
}
