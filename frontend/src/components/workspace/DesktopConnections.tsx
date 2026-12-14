import { useAuthStore } from '../../stores/useAuthStore'
import { sidebarAgentSource, sidebarRows, sidebarTabScope, useRestoredSidebarTabs } from './sidebarAgentSource'
import { SSHMachineBadge } from '../SSHMachineBadge'
import { requestSidebarProjectAction, type SidebarProjectAction } from '../../products/work/sidebarProjectActions'
import { listProjectSideChats, projectChatCreated, withCreatedChats, type ProjectChatCreated } from '../../products/work/sideChatListCache'
import { useCapabilitiesStore } from '../../stores/useCapabilitiesStore'
import { useTerminalConversationSelection } from '../../products/work/terminalConversationSelection'
import { useSidebarToolTabsStore } from '../../products/work/sidebarToolTabs'
import { AddPreviewTabDialog } from '../../products/work/SidebarToolTabCanvas'
import { markSidebarInteraction, revealSidebarTarget, sidebarProjectShortcuts } from '../../utils/sidebarProjectOrder'
import { teamSideChats } from '../../products/work/teamApi'
import { queueTeammateAgent } from '../../products/work/openTeammateAgent'
import { agentsElsewhere, lastAgentsElsewhere } from '../../products/work/agentsElsewhere'
import { matchesWorkConversation, workConversationAgent, workConversationKey } from '../../utils/workConversationKey'
import { openAgentTab } from '../../utils/openAgentTab'
import { agentApi, getAuthToken, getDesktopApiBaseUrl, getLocalApiBaseUrl } from '../../services/api'
import type { AgentProfileSideChat } from '../../services/api-types'
import { openAppPage, openAppProduct, useProjectsPage } from '../../utils/appNavigation'
import { useCompanyPageStore } from '../../products/work/company/companyPageStore'
import { openProjectInPlace } from '../../utils/openProjectInPlace'
import { openProductWorkspace } from '../../utils/productWorkspaceNavigation'
import { useProductSurfaceStore } from '../../stores/useProductSurfaceStore'
import type { ProductRoute } from '../../utils/productRoutes'
import { productRoutePath } from '../../utils/productRoutes'
import { useLiveRefetch } from '../../hooks/useLiveRefetch'
import { useMobileViewport } from '../../hooks/useMobileViewport'
import { openConnectedServers } from './ConnectedServersMenuItem'
import { useProjectMenuHistoryStore, connectedWorkHistoryScope, connectedWorkOwner } from '../../stores/useProjectMenuHistoryStore'
import { connectedProjectKey } from '../../utils/connectedWorkPresentation'
import { isCaptureMode } from '../../utils/captureMode'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'
import { desktopLabels } from '../../utils/desktopPlatform'
import { Fragment, useCallback, useEffect, useRef, useState, useSyncExternalStore, type ReactNode } from 'react'
import { connectedLocations, hasDesktopConnections, useConnectedWorkPolling, useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import type { DesktopConnection, DesktopProject } from '../../services/desktopConnections'
import { SidebarProjectRow, openSidebarProject } from './SidebarServerGroup'
import { macCrewStateText, type CrewLocationFields } from './macCrews'
import { PinnedCrewOrderMenu } from './PinnedCrewOrderMenu'
import { useCrewAgentsStore, type CrewAgentRow, type CrewClosedAgent } from '../chat/AgentCard'
import { SidebarCrewAgents, type SidebarLoadedAgents } from './SidebarCrewAgents'
import { SidebarProjectDashboards } from './SidebarProjectDashboards'
import { LinkedProjectAgents, ProjectAgents } from '../../products/work/ProjectAgents'
import { SidebarProjectWorkflows } from './SidebarProjectWorkflows'
import { useDeveloperMode } from '../../products/work/useDeveloperTools'
import { ArrowLeftRight, Cloud, Folder, LayoutGrid, ListPlus, Pin, Search, Server, X } from 'lucide-react'
import { SidebarSectionBlock, hasDraggedProject, readDraggedProjectKey } from './SidebarSectionBlock'
import { SectionLinkPromptDialog, type SectionLinkPromptState } from './SectionLinkPromptDialog'
import {
  executeSectionLinkOperations,
  linkAllProjectsInSection,
  prepareSectionLinkCandidates,
  prepareSectionUnlinkCandidates,
  unlinkAllProjectsInSection,
  type SectionProjectRef,
} from './sectionProjectLinking'
import { TID } from '../../testids'
import { useSidebarExpansionStore, sidebarExpansionKey } from '../../stores/useSidebarExpansionStore'
import { runtimeNeedsUserInput } from '../../utils/runtimeActivity'
import { hasActiveSessionWork } from '../../utils/activitySessions'
import { useChatStore } from '../../stores/useChatStore'
import { useShallow } from 'zustand/react/shallow'
import { isSharedProject, useMenuFilter } from './ProjectFilter'
import { SidebarThreadsView, readSidebarViewMode, writeSidebarViewMode, type SidebarViewMode } from './SidebarThreadsView'
import { collectSidebarMenuProjects, isOpenSidebarProject } from './sidebarMenuProjects'
import { CREW_PRODUCT } from '../../products/work/projectProduct'
import { warmRemoteWorkSession } from '../../products/work/workSessions'
import { prefetchRemoteChatHistory } from '../../products/work/remoteWarmup'
import { reportClientEvent } from '../../services/clientEvents'
import { consumeTrackedCreatedProject, hasPendingTrackedCreatedProjects } from './WorkspaceProjectsProvider'

const MAX_PINNED_REMOTE_WARMUP = 6
const PINNED_REMOTE_WARMUP_DELAY_MS = 400


/** Wire DesktopProject plus navigation/Mac-relay fields and client-only selected state. */
type SidebarProject = DesktopProject & CrewLocationFields & { selected?: boolean; shared_agents?: number }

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
type ProjectMenuProps = {
  children?: ReactNode
  top?: ReactNode
  projects?: SidebarProject[]
  directory?: boolean
}

// In a remote window the auth store follows that server, not the local menu owner.
function subscribeToMenuOwner(notify: () => void) {
  const changed = (event: StorageEvent) => {
    if (event.key === 'auth-storage' || event.key === null) notify()
  }
  window.addEventListener('storage', changed)
  return () => window.removeEventListener('storage', changed)
}

export function DesktopConnections({ projects = [], ...props }: ProjectMenuProps) {
  const account = useSyncExternalStore(subscribeToMenuOwner, connectedWorkOwner, () => '')
  return <ProjectMenu key={account} account={account} {...props} projects={projects} />
}

/** Reuse the same admitted inventory and pin store in both views. */
function ProjectMenu({ children, top, projects, directory, account }: ProjectMenuProps & { projects: SidebarProject[]; account: string }) {
  const creationProjectId = useCrewAgentsStore(state => state.projectId)
  const canAddAgent = useCrewAgentsStore(state => state.canAdd)
  const canImportChat = useCrewAgentsStore(state => state.canImportChat)
  const canDiscoverSkills = useCrewAgentsStore(state => state.canDiscoverSkills)
  const localMode = useCapabilitiesStore(state => state.capabilities?.local_mode === true)
  const isMobile = useMobileViewport()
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
  const { pinned, recent, sections, canPin, setPinned, movePinned, createSection, renameSection, deleteSection, toggleSectionCollapsed, moveSection, assignProjectToSection } = useWorkHistory(historyScope)
  const [creatingSection, setCreatingSection] = useState<{ assignKey?: string } | null>(null)
  const [newSectionName, setNewSectionName] = useState('')
  const [sectionLinkPromptQueue, setSectionLinkPromptQueue] = useState<SectionLinkPromptState[]>([])
  const sectionLinkPrompt = sectionLinkPromptQueue[0] ?? null
  const enqueueSectionLinkPrompts = (prompts: SectionLinkPromptState[]) => {
    if (prompts.length === 0) return
    setSectionLinkPromptQueue(prev => [...prev, ...prompts])
  }
  const dismissSectionLinkPrompt = () => {
    setSectionLinkPromptQueue(prev => prev.slice(1))
  }
  const [addingPreviewProjectId, setAddingPreviewProjectId] = useState<string | null>(null)
  const [pinnedDragOver, setPinnedDragOver] = useState(false)
  const [moreDragOver, setMoreDragOver] = useState(false)
  const projectsPageOpen = useProjectsPage()
  const [sidebarMode, setSidebarMode] = useState<SidebarViewMode>(() => readSidebarViewMode(historyScope))
  const selectSidebarMode = (next: SidebarViewMode) => {
    setSidebarMode(next)
    writeSidebarViewMode(historyScope, next)
  }
  const activeSessions = useChatStore(state => state.activeSessionsCache)
  const [needsOnly, setNeedsOnly] = useState(false)
  const [query, setQuery] = useState('')
  const [tab, setTab] = useState('all')
  const { error: filterError } = useMenuFilter(Boolean(directory))
  // A server project shows a cloud after its name; hovering says where it runs and the person's role (#4331).
  const unreachable = (connection: DesktopConnection) => connection.id !== 'local' && connection.id !== active && Boolean(inventory[connection.id]) && inventory[connection.id]?.status !== 'connected'
  const serverLineFor = (project: SidebarProject, connection: DesktopConnection) => {
    const server = connection.name || 'the server'
    if (unreachable(connection)) return inventory[connection.id]?.status === 'sign_in' ? `Runs on ${server} · sign in to it again on the Servers page` : `Runs on ${server} · can't reach it right now`
    const role = { owner: 'you own it', co_owner: 'you are a co-owner', user: 'you are a User' }[project.role || ''] || (project.owned_by_caller ? 'you own it' : '')
    return `Runs on ${server}${role ? ` · ${role}` : ''}`
  }
  const open = (project: typeof rows[number]) => {
    if (unreachable(project.connection)) {
      useChatStore.getState().addToast(`Can't reach ${project.connection.name || 'the server'} right now, so ${project.name} can't open here. Try again in a minute, or open it on its website.`, 'error')
      return
    }
    if (project.connection.id === active) {
      openSidebarProject(project.kind, project.id)
      return
    }
    if (project.kind === 'crew') { openProjectInPlace(project.connection.id, { surface: 'work', id: project.id }, 'left_menu'); return }
    void window.electronAPI?.openDesktopConnection?.(project.connection.id, productRoutePath({ surface: 'work', id: project.id }))
      .catch(() => useConnectedWorkStore.setState({ error: 'Could not open this server. Try again.' }))
  }
  // The website has no delete for a Mac copy (owner, 12 Nov): its row offers the existing project delete instead.
  const removeOnlineCopy = (project: typeof rows[number]) => {
    void agentApi.deleteAgentProfileProject('work', project.id)
      .then(() => {
        useChatStore.getState().addToast(`Removed the online copy of “${project.name}”. Your Mac project is unchanged.`, 'success')
        void state.refresh()
      })
      .catch(() => {
        useChatStore.getState().addToast('Could not remove the online copy. Try again.', 'error')
      })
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
  const recentKeys = recentRows.map(keyFor).join(',')
  useEffect(() => {
    if (!directory && !captureMode) console.info('[LEFT_MENU] event=recent_projects', { projects: recentKeys, pinned: pinnedRows.length })
  }, [directory, captureMode, recentKeys, pinnedRows.length])
  const pinnedKeys = new Set(pinned ?? [])
  const toSectionProjectRef = (row: typeof rows[number]): SectionProjectRef => ({
    id: row.id,
    name: row.name,
    connectionId: row.connection.id,
    connectionKind: row.connection.kind,
    connectionName: row.connection.id === 'local' ? desktopLabels().ThisComputer : (row.connection.name || 'Server'),
    ownedByCaller: row.owned_by_caller !== false,
    offline: unreachable(row.connection),
  })
  const promptMoveOutOfSection = (subjectRow: typeof rows[number], prevSectionId: string) => {
    const prevSec = resolvedSections.find(sec => sec.id === prevSectionId)
    if (!prevSec || subjectRow.kind !== 'crew') return
    const remaining = prevSec.projects
      .filter(p => p.kind === 'crew' && keyFor(p) !== keyFor(subjectRow))
      .map(toSectionProjectRef)
    if (remaining.length === 0) return
    const subjectRef = toSectionProjectRef(subjectRow)
    void prepareSectionUnlinkCandidates(subjectRef, remaining, active)
      .then(candidates => {
        if (candidates.length > 0) {
          enqueueSectionLinkPrompts([{ kind: 'unlink', sectionName: prevSec.name, subject: subjectRef, candidates }])
        }
      })
      .catch(() => undefined)
  }
  const assignProjectWithLinkPrompt = (projectKey: string, nextSectionId: string | null) => {
    const prevSectionId = sectionByProjectKey.get(projectKey) ?? null
    const subjectRow = rowsByKey.get(projectKey)
    assignProjectToSection(projectKey, nextSectionId)
    if (!subjectRow || subjectRow.kind !== 'crew' || prevSectionId === nextSectionId) return
    const subjectRef = toSectionProjectRef(subjectRow)
    const prevSec = prevSectionId ? resolvedSections.find(sec => sec.id === prevSectionId) : undefined
    const nextSec = nextSectionId ? resolvedSections.find(sec => sec.id === nextSectionId) : undefined
    const prevSiblings = prevSec
      ? prevSec.projects.filter(p => p.kind === 'crew' && keyFor(p) !== projectKey).map(toSectionProjectRef)
      : []
    const nextSiblings = nextSec
      ? nextSec.projects.filter(p => p.kind === 'crew' && keyFor(p) !== projectKey).map(toSectionProjectRef)
      : []
    if (prevSiblings.length === 0 && nextSiblings.length === 0) return
    void Promise.all([
      prevSec && prevSiblings.length > 0
        ? prepareSectionUnlinkCandidates(subjectRef, prevSiblings, active).catch(() => [])
        : Promise.resolve([]),
      nextSec && nextSiblings.length > 0
        ? prepareSectionLinkCandidates(subjectRef, nextSiblings, active).catch(() => [])
        : Promise.resolve([]),
    ]).then(([unlinkCandidates, linkCandidates]) => {
      const nextPrompts: SectionLinkPromptState[] = []
      if (prevSec && unlinkCandidates.length > 0) {
        nextPrompts.push({ kind: 'unlink', sectionName: prevSec.name, subject: subjectRef, candidates: unlinkCandidates })
      }
      if (nextSec && linkCandidates.length > 0) {
        nextPrompts.push({ kind: 'link', sectionName: nextSec.name, subject: subjectRef, candidates: linkCandidates })
      }
      enqueueSectionLinkPrompts(nextPrompts)
    })
  }
  const setPinnedWithLinkPrompt = (projectKey: string, nextPinned: boolean) => {
    const prevSectionId = nextPinned ? (sectionByProjectKey.get(projectKey) ?? null) : null
    const subjectRow = rowsByKey.get(projectKey)
    setPinned(projectKey, nextPinned)
    if (prevSectionId && subjectRow) {
      promptMoveOutOfSection(subjectRow, prevSectionId)
    }
  }
  const requestDeleteSection = (section: typeof resolvedSections[number]) => {
    const crewProjects = section.projects.filter(p => p.kind === 'crew').map(toSectionProjectRef)
    if (crewProjects.length >= 2) {
      enqueueSectionLinkPrompts([{ kind: 'delete', sectionId: section.id, sectionName: section.name, projects: crewProjects }])
      return
    }
    deleteSection(section.id)
  }
  const linkAllInExistingSection = (section: typeof resolvedSections[number]) => {
    const crewProjects = section.projects.filter(p => p.kind === 'crew').map(toSectionProjectRef)
    if (crewProjects.length < 2) return
    void linkAllProjectsInSection(crewProjects, active).then(res => {
      const skippedCount = res.skipped?.length ?? 0
      if (res.succeeded.length > 0 && res.failed.length === 0 && skippedCount === 0) {
        useChatStore.getState().addToast(`Linked ${res.succeeded.length} ${res.succeeded.length === 1 ? 'project pair' : 'project pairs'} in “${section.name}”.`, 'success')
      } else if (res.succeeded.length > 0 && (res.failed.length > 0 || skippedCount > 0)) {
        const parts: string[] = []
        if (res.failed.length > 0) parts.push(`${res.failed.length} failed`)
        if (skippedCount > 0) parts.push(`${skippedCount} skipped`)
        useChatStore.getState().addToast(`Linked ${res.succeeded.length} in “${section.name}” (${parts.join(', ')}).`, 'error')
      } else if (res.failed.length > 0) {
        useChatStore.getState().addToast(`Could not link projects in “${section.name}”.`, 'error')
      } else if (skippedCount > 0) {
        useChatStore.getState().addToast(`Skipped ${skippedCount} ${skippedCount === 1 ? 'project' : 'projects'} in “${section.name}” (${res.skipped![0].reason}).`, 'error')
      } else {
        useChatStore.getState().addToast(`Projects in “${section.name}” are already linked.`, 'success')
      }
    })
  }
  // Warm pinned remote projects sequentially after startup so switching to them renders on frame 1 (#7114).
  const pinnedRemoteTargets = !directory && desktop
    ? pinnedRows
      .filter(project => project.kind === 'crew' && project.connection.id !== active && !unreachable(project.connection))
      .slice(0, MAX_PINNED_REMOTE_WARMUP)
    : []
  const pinnedRemoteWarmKey = pinnedRemoteTargets.map(project => `${project.connection.id}:${project.id}`).join(',')
  useEffect(() => {
    if (!pinnedRemoteWarmKey) return
    const ids = pinnedRemoteWarmKey.split(',').map(entry => entry.slice(entry.indexOf(':') + 1)).filter(Boolean)
    if (ids.length === 0) return
    let cancelled = false
    const identity = captureChatIdentity()
    const timer = window.setTimeout(() => {
      void (async () => {
        for (const id of ids) {
          if (cancelled || !isChatIdentityCurrent(identity)) return
          await warmRemoteWorkSession(CREW_PRODUCT, id, 'pinned')
        }
      })()
    }, PINNED_REMOTE_WARMUP_DELAY_MS)
    return () => {
      cancelled = true
      window.clearTimeout(timer)
    }
  }, [pinnedRemoteWarmKey])
  // Close the blind step from New project -> listed in the left menu (#7242).
  useEffect(() => {
    if (directory || !hasPendingTrackedCreatedProjects()) return
    for (const row of rows) {
      const tracked = consumeTrackedCreatedProject(row.id)
      if (!tracked) continue
      console.info('[CREW_PROJECT]', {
        event: 'menu_listed',
        project: row.id,
        connection: row.connection.id,
        place: tracked.place,
        ms: Date.now() - tracked.at,
      })
      reportClientEvent('project_menu_listed', { project: row.id, detail: tracked.place })
    }
  }, [directory, rows])
  const renderProject = (project: typeof rows[number], pinnedShortcut: boolean) => {
    const { location: where, mac, state: crewState, connection, ...rest } = project
    const key = keyFor(project)
    // An SSH machine's projects open in this window (the Mac stays the active connection) and their requests go to the
    // machine, so the owner gets the same project menu there: settings, new agent, delete.
    const sshProject = desktop && connection.kind === 'ssh'
    const here = connection.id === active || sshProject
    const pinnedIndex = pinnedRows.findIndex(item => keyFor(item) === key)
    const move = (offset: number) => {
      const target = pinnedRows[pinnedIndex + offset]
      if (target) movePinned(key, keyFor(target))
    }
    const crew = project.kind === 'crew'
    const selectedProject = isOpenProject(project)
    const currentCrew = here && crew && selectedProject && creationProjectId === project.id
    // The directory tells us whether this person can build here. Exact action availability belongs to the open project.
    const openForAction = here && crew && !currentCrew && project.mode === 'builder'
    const currentOpenCrew = crew && selectedProject && creationProjectId === project.id
    const canCreateAgent = currentOpenCrew
      ? canAddAgent
      : crew && !unreachable(connection) && project.mode === 'builder' && (here || desktop)
    const fromCrew = (kind: SidebarProjectAction) => () => {
      const dispatchHere = kind === 'new' ? currentOpenCrew : currentCrew
      if (!dispatchHere) {
        requestSidebarProjectAction(project.id, kind, () => open(project))
      } else if (kind === 'new') {
        window.dispatchEvent(new CustomEvent('crew-new-agent', { detail: { projectId: project.id } }))
      } else if (kind === 'settings') {
        window.dispatchEvent(new CustomEvent('crew-project-settings', { detail: { projectId: project.id } }))
      } else if (kind === 'delete') {
        window.dispatchEvent(new CustomEvent('crew-project-delete', { detail: { projectId: project.id } }))
      } else {
        window.dispatchEvent(new CustomEvent('crew-agent-import', { detail: { projectId: project.id, kind } }))
      }
    }
    const row = (agentsExpanded?: boolean, onToggleAgents?: () => void, activityLabel?: string, activityTitle?: string, expand?: () => void, onPrefetchDefault?: () => void) => <SidebarProjectRow {...rest} agentsExpanded={agentsExpanded} onToggleAgents={onToggleAgents} activityLabel={agentsExpanded === false || activityTitle ? activityLabel : undefined} activityTitle={activityTitle}
      onMoveUp={pinnedShortcut && canPin && pinnedIndex > 0 ? () => move(-1) : undefined} onMoveDown={pinnedShortcut && canPin && pinnedIndex >= 0 && pinnedIndex < pinnedRows.length - 1 ? () => move(1) : undefined}
      selected={selectedProject}
      onPrefetch={crew && connection.id !== active && !unreachable(connection) ? (onPrefetchDefault ?? (() => { void warmRemoteWorkSession(CREW_PRODUCT, project.id, 'hover') })) : undefined}
      location={desktop && connection.id !== 'local' ? connection.name : undefined} remote={desktop && connection.id !== 'local'} remoteKind={connection.kind} serverColor={connection.accent_color} showLocation={desktop} serverLine={desktop && connection.id !== 'local' ? serverLineFor(project, connection) : undefined}
      pinned={pinnedKeys.has(key)} onTogglePin={canPin && crew ? () => setPinnedWithLinkPrompt(key, !pinnedKeys.has(key)) : undefined}
      sections={canPin && crew ? sectionMenuOptions : undefined}
      currentSectionId={sectionByProjectKey.get(key) ?? null}
      onMoveToSection={canPin && crew ? sectionId => assignProjectWithLinkPrompt(key, sectionId) : undefined}
      onCreateSectionForProject={canPin && crew ? () => { setCreatingSection({ assignKey: key }); setNewSectionName('') } : undefined}
      draggableProjectKey={canPin && crew ? key : undefined}
      onNewAgent={canCreateAgent ? fromCrew('new') : undefined}
      onAddTerminalTab={here && crew && project.mode === 'builder' && project.owned_by_caller !== false ? () => { expand?.(); useSidebarToolTabsStore.getState().addTerminalTab(project.id) } : undefined}
      onAddPreviewTab={here && crew && project.mode === 'builder' && project.owned_by_caller !== false ? () => { expand?.(); setAddingPreviewProjectId(project.id) } : undefined}
      onImportLocalChat={(currentCrew ? canImportChat : openForAction && localMode && project.owned_by_caller !== false) ? fromCrew('chat') : undefined}
      onDiscoverSkills={(currentCrew ? canDiscoverSkills : openForAction) ? fromCrew('skills') : undefined}
      onSettings={(here && crew && project.mode === 'builder') ? fromCrew('settings') : undefined}
      onDeleteProject={(here && crew && project.mode === 'builder' && project.owned_by_caller !== false && !(!desktop && where === 'mac')) ? fromCrew('delete') : undefined}
      onRemoveOnlineCopy={!desktop && crew && where === 'mac' && project.owned_by_caller !== false ? () => removeOnlineCopy(project) : undefined}
      stateLine={where === 'mac' ? macCrewStateText(crewState) : undefined} offline={(where === 'mac' && mac?.online === false) || unreachable(connection)} onMac={where === 'mac' ? (mac?.online ? 'on' : 'off') : undefined} machineKind={where === 'mac' ? mac?.machine_kind : undefined} machineName={where === 'mac' ? mac?.name : undefined}
      onOpen={() => {
        // Opening a project shows its agents here too, wherever it lives (owner, 10 Nov).
        expand?.()
        open(project)
      }} />
    return crew
      ? <ExpandableCrew key={key} account={account} projectId={project.id} connectionId={connection.id} macCopy={where === 'mac'} selected={isOpenProject(project)} initialOpen={pinnedShortcut || isOpenProject(project)}>{row}</ExpandableCrew>
      : <Fragment key={key}>{row()}</Fragment>
  }
  if (!directory) {
    const projectIds = new Set(rows.map(project => project.id))
    const runningProjectIds = new Set<string>()
    const waitingProjectIds = new Set<string>()
    for (const session of activeSessions) {
      if (!session.crew_project_id || !projectIds.has(session.crew_project_id)) continue
      if (hasActiveSessionWork(session)) runningProjectIds.add(session.crew_project_id)
      else if (runtimeNeedsUserInput(session)) waitingProjectIds.add(session.crew_project_id)
    }
    const sectionedRows = resolvedSections.flatMap(sec => sec.projects)
    const threadProjects = [
      ...(openRow ? [openRow] : []),
      ...pinnedRows,
      ...sectionedRows,
      ...recentRows,
      ...rows.filter(project => runningProjectIds.has(project.id) || waitingProjectIds.has(project.id)),
      ...(pinnedRows.length === 0 && sectionedRows.length === 0 && recentRows.length === 0 ? rows.slice(0, 8) : []),
    ].filter((project, index, all) => all.findIndex(other => other.id === project.id) === index).slice(0, 12)
    const switchButtonClass = 'inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] font-medium text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
    const switchToThreads = rows.length > 0 && <button type="button" data-testid={TID.SIDEBAR_THREADS_TOGGLE} onClick={() => selectSidebarMode('threads')} aria-label="Switch to Threads view" className={switchButtonClass}>
      <ArrowLeftRight className="h-3 w-3 shrink-0" aria-hidden="true" />
      <span>Threads</span>
    </button>
    const switchToProjects = <button type="button" data-testid={TID.SIDEBAR_THREADS_TOGGLE} onClick={() => selectSidebarMode('projects')} aria-label="Switch to Projects view" className={switchButtonClass}>
      <ArrowLeftRight className="h-3 w-3 shrink-0" aria-hidden="true" />
      <span>Projects</span>
    </button>
    const headerControls = isMobile ? null : switchToThreads
    const commitNewSection = () => {
      const id = createSection(newSectionName)
      if (id && creatingSection?.assignKey) assignProjectToSection(creatingSection.assignKey, id)
      setCreatingSection(null)
      setNewSectionName('')
    }
    const sectionActivity = (projectsInSection: typeof rows): 'running' | 'waiting' | undefined => {
      if (projectsInSection.some(project => runningProjectIds.has(project.id))) return 'running'
      if (projectsInSection.some(project => waitingProjectIds.has(project.id))) return 'waiting'
      return undefined
    }
    // Only activity outside the visible shortcuts belongs on All projects.
    const hiddenMoreRows = rows.filter(project => !pinnedRows.includes(project) && !sectionedKeys.has(keyFor(project)) && !recentRows.includes(project))
    const moreActivity = sectionActivity(hiddenMoreRows)
    return <div className="flex min-h-0 flex-1 flex-col" aria-label="Connected work">
      <div className="no-scrollbar flex min-h-0 flex-1 flex-col overflow-y-auto px-2 pb-3" data-sidebar-project-scroll onPointerDownCapture={() => markSidebarInteraction()}>
        {top}
        {!isMobile && sidebarMode === 'threads' ? (
          <SidebarThreadsView projects={threadProjects} scope={historyScope} switchControl={switchToProjects} />
        ) : <>
          {pinnedRows.length > 0 && <section
            aria-label="Pinned projects"
            onDragOver={event => {
              if (!hasDraggedProject(event)) return
              event.preventDefault()
              event.dataTransfer.dropEffect = 'move'
              if (!pinnedDragOver) setPinnedDragOver(true)
            }}
            onDragLeave={event => { if (!event.currentTarget.contains(event.relatedTarget as Node | null)) setPinnedDragOver(false) }}
            onDrop={event => {
              const dropped = readDraggedProjectKey(event)
              setPinnedDragOver(false)
              if (!dropped) return
              event.preventDefault()
              setPinnedWithLinkPrompt(dropped, true)
            }}
            className={`mb-2.5 shrink-0 space-y-1 rounded-lg border transition-colors ${pinnedDragOver ? 'border-primary/60 bg-primary/10' : 'border-transparent'}`}
          >
            <div className="flex items-center justify-between px-2 pb-1 pt-2">
              <h2 className="text-xs font-medium text-muted-foreground">Pinned</h2>
              {headerControls}
            </div>
            <div className="space-y-1">
              {pinnedRows.map(project => renderProject(project, true))}
            </div>
          </section>}

          {recentRows.length > 0 && <section aria-label="Recent projects" className="mb-2.5 shrink-0 space-y-1">
            <div className="flex items-center justify-between px-2 pb-1 pt-2">
              <h2 className="text-xs font-medium text-muted-foreground">Recent</h2>
              {pinnedRows.length === 0 && headerControls}
            </div>
            <div className="space-y-1">
              {recentRows.map(project => renderProject(project, false))}
            </div>
          </section>}

          {recentRows.length === 0 && pinnedRows.length === 0 && resolvedSections.length > 0 && headerControls && <div className="flex justify-end px-2 pb-1 pt-2">{headerControls}</div>}

          {resolvedSections.map((section, index) => (
            <SidebarSectionBlock
              key={section.id}
              id={section.id}
              name={section.name}
              count={section.projects.length}
              collapsed={Boolean(section.collapsed)}
              activityState={sectionActivity(section.projects)}
              canMoveUp={index > 0}
              canMoveDown={index < resolvedSections.length - 1}
              onToggle={() => toggleSectionCollapsed(section.id)}
              onRename={nextName => renameSection(section.id, nextName)}
              onMoveUp={() => moveSection(section.id, -1)}
              onMoveDown={() => moveSection(section.id, 1)}
              onLinkProjects={() => linkAllInExistingSection(section)}
              onDelete={() => requestDeleteSection(section)}
              onDropProject={droppedKey => assignProjectWithLinkPrompt(droppedKey, section.id)}
            >
              {section.projects.map(project => renderProject(project, false))}
            </SidebarSectionBlock>
          ))}

          {!isMobile && (creatingSection ? (
            <form
              className="mb-2 flex items-center gap-1 px-1 pt-1"
              onSubmit={event => { event.preventDefault(); commitNewSection() }}
              onBlur={event => {
                if (!newSectionName.trim() && !event.currentTarget.contains(event.relatedTarget as Node | null)) {
                  setCreatingSection(null)
                  setNewSectionName('')
                }
              }}
            >
              <input
                type="text"
                aria-label="New section name"
                autoFocus
                placeholder="Section name (e.g. Clients)"
                value={newSectionName}
                onChange={event => setNewSectionName(event.target.value)}
                onKeyDown={event => { if (event.key === 'Escape') { event.preventDefault(); setCreatingSection(null); setNewSectionName('') } }}
                className="h-7 min-w-0 flex-1 rounded-md border border-primary/50 bg-background px-2 text-xs text-foreground placeholder:text-muted-foreground focus:outline-none focus:ring-2 focus:ring-ring"
              />
              <button type="submit" disabled={!newSectionName.trim()} className="h-7 shrink-0 rounded-md bg-foreground px-2.5 text-xs font-medium text-background disabled:opacity-40">Add</button>
              <button
                type="button"
                aria-label="Cancel new section"
                title="Cancel"
                onClick={() => { setCreatingSection(null); setNewSectionName('') }}
                className="flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              >
                <X className="h-3.5 w-3.5" aria-hidden="true" />
              </button>
            </form>
          ) : (
            canPin && rows.length > 0 && (
              <div className="mb-1 px-1 pt-0.5">
                <button
                  type="button"
                  onClick={() => { setCreatingSection({}); setNewSectionName('') }}
                  aria-label="New section"
                  title="Create a collapsible section"
                  className="flex w-full items-center gap-1.5 rounded-md px-1.5 py-1 text-xs font-medium text-muted-foreground transition-colors hover:bg-muted/70 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                >
                  <ListPlus className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                  <span>New section</span>
                </button>
              </div>
            )
          ))}

          {/* Unified All projects entry replaces the nested More projects tree (Design A, #7253); dropping here unpins. */}
          {rows.length > 0 && <section
            aria-label="All projects"
            onDragOver={event => {
              if (!hasDraggedProject(event)) return
              event.preventDefault()
              event.dataTransfer.dropEffect = 'move'
              if (!moreDragOver) setMoreDragOver(true)
            }}
            onDragLeave={event => { if (!event.currentTarget.contains(event.relatedTarget as Node | null)) setMoreDragOver(false) }}
            onDrop={event => {
              const dropped = readDraggedProjectKey(event)
              setMoreDragOver(false)
              if (!dropped) return
              event.preventDefault()
              assignProjectWithLinkPrompt(dropped, null)
              setPinned(dropped, false)
            }}
            className={`mb-2 shrink-0 rounded-lg border transition-colors ${moreDragOver ? 'border-primary/60 bg-primary/10' : 'border-transparent'}`}
          >
            <div className="flex items-center justify-between gap-1 px-1 py-0.5">
              <button
                type="button"
                data-theme-row="navigation"
                aria-current={projectsPageOpen ? 'page' : undefined}
                onClick={() => {
                  console.info('[LEFT_MENU] event=all_projects_open', { total: rows.length, pinned: pinnedRows.length, sections: resolvedSections.length })
                  useCompanyPageStore.getState().setOpen(false)
                  openAppPage('/projects')
                  window.dispatchEvent(new Event('close-app-sidebar'))
                }}
                className={`flex min-w-0 flex-1 items-center gap-2 rounded-lg px-1.5 py-1 text-left text-xs font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring max-md:min-h-11 max-md:rounded-xl max-md:px-2.5 max-md:text-[14.5px] ${projectsPageOpen ? 'bg-muted text-foreground' : 'text-muted-foreground hover:bg-muted/70 hover:text-foreground'}`}
              >
                <LayoutGrid className="h-3.5 w-3.5 shrink-0 max-md:h-4 max-md:w-4" aria-hidden="true" />
                <span className="truncate">All projects</span>
                <span className="ml-auto shrink-0 text-[11px] tabular-nums opacity-75 max-md:text-xs">{rows.length}</span>
                {moreActivity && (
                  <span
                    aria-label={moreActivity === 'running' ? 'Running' : 'Needs your input'}
                    title={moreActivity === 'running' ? 'Another project is running' : 'Another project needs your input'}
                    className={`h-1.5 w-1.5 shrink-0 rounded-full ${moreActivity === 'running' ? 'bg-info' : 'bg-[hsl(var(--warning))]'}`}
                  />
                )}
              </button>
              {recentRows.length === 0 && pinnedRows.length === 0 && resolvedSections.length === 0 && headerControls}
            </div>
          </section>}

          {rows.length === 0 && headerControls && <div className="flex justify-end px-2 pt-2">{headerControls}</div>}
        </>}
      </div>
      {addingPreviewProjectId && (
        <AddPreviewTabDialog
          projectId={addingPreviewProjectId}
          onClose={() => setAddingPreviewProjectId(null)}
        />
      )}
      {sectionLinkPrompt && (
        <SectionLinkPromptDialog
          prompt={sectionLinkPrompt}
          onClose={dismissSectionLinkPrompt}
          onConfirmLink={async ops => {
            const res = await executeSectionLinkOperations('link', ops)
            if (res.succeeded.length > 0 && res.failed.length === 0) {
              useChatStore.getState().addToast(`Linked with ${res.succeeded.length} ${res.succeeded.length === 1 ? 'project' : 'projects'}.`, 'success')
            }
            return res
          }}
          onConfirmUnlink={async ops => {
            const res = await executeSectionLinkOperations('unlink', ops)
            if (res.succeeded.length > 0 && res.failed.length === 0) {
              useChatStore.getState().addToast(`Unlinked from ${res.succeeded.length} ${res.succeeded.length === 1 ? 'project' : 'projects'}.`, 'success')
            }
            return res
          }}
          onConfirmDelete={async unlinkAll => {
            if (sectionLinkPrompt.kind !== 'delete') return
            const { sectionId, sectionName, projects: secProjects } = sectionLinkPrompt
            deleteSection(sectionId)
            if (unlinkAll) {
              const res = await unlinkAllProjectsInSection(secProjects, active)
              if (res.succeeded.length > 0) {
                useChatStore.getState().addToast(`Deleted “${sectionName}” and unlinked ${res.succeeded.length} ${res.succeeded.length === 1 ? 'pair' : 'pairs'}.`, 'success')
              } else {
                useChatStore.getState().addToast(`Deleted “${sectionName}”.`, 'success')
              }
            }
          }}
        />
      )}
    </div>
  }

  // A simple Projects page (owner, 24 Nov: "a simplified ui… something better"): yours and shared with you, one grey
  // line per row, no ownership chips. Tabs for easy navigation (owner, 27 Nov, approved mockup): All, Recent, Yours,
  // Shared with you, Teams and one tab per server ("☁ <server>"); a tab with nothing in it is not shown.
  const normalizedQuery = query.trim().toLocaleLowerCase()
  // One row per project name among your own (owner, 24 Nov): a Mac project and its online pairs are one project to
  // you. The row on this Mac wins, so opening it opens your Mac's copy.
  const ownOrder = (row: typeof rows[number]) => row.connection.id === active ? 0 : 1
  const ownByName = new Map<string, typeof rows[number]>()
  for (const row of [...rows].filter(row => !isSharedProject(row)).sort((a, b) => ownOrder(a) - ownOrder(b))) {
    const name = row.name.toLocaleLowerCase()
    if (!ownByName.has(name)) ownByName.set(name, row)
  }
  const listed = rows.filter(row => isSharedProject(row) || ownByName.get(row.name.toLocaleLowerCase()) === row)
  const recentOrder = new Map((recent ?? []).map((key, index) => [key, index]))
  const byRecent = (a: typeof rows[number], b: typeof rows[number]) =>
    (recentOrder.get(keyFor(a)) ?? Infinity) - (recentOrder.get(keyFor(b)) ?? Infinity) || a.name.localeCompare(b.name)
  const matches = (row: typeof rows[number]) =>
    row.name.toLocaleLowerCase().includes(normalizedQuery)
    || (desktop && row.connection.id === 'local' ? 'this mac' : row.connection.name.toLocaleLowerCase()).includes(normalizedQuery)
  const shown = listed.filter(matches).sort(byRecent)
  const placeName = (connection: DesktopConnection) => connection.id === 'local' ? '' : connection.name
  // Recent first (owner, 24 Nov): the last five opened, then everything else as yours or shared with you.
  // Recent is what you worked on here, on this Mac (owner, 24 Nov), not projects opened on other networks.
  const recentShown = normalizedQuery ? [] : shown.filter(row => row.connection.id === active && recentOrder.has(keyFor(row))).slice(0, 5)
  const rest = shown.filter(row => !recentShown.includes(row))
  const allGroups = [
    { id: 'recent', name: 'Recent', projects: recentShown },
    { id: 'yours', name: 'Yours', projects: rest.filter(row => !isSharedProject(row)) },
    { id: 'shared', name: 'Shared with you', projects: rest.filter(row => isSharedProject(row)) },
  ]
  const recentRowsAll = listed.filter(row => row.connection.id === active && recentOrder.has(keyFor(row))).sort(byRecent).slice(0, 5)
  // A Team project: a Mac project in a Team, or a Team's project kept on this Mac.
  const inTeam = (row: typeof rows[number]) => Boolean(row.team_live) || (isSharedProject(row) && row.connection.id === active)
  const tabs = [
    { id: 'all', name: 'All', projects: listed },
    { id: 'recent', name: 'Recent', projects: recentRowsAll },
    { id: 'yours', name: 'Yours', projects: listed.filter(row => !isSharedProject(row)) },
    { id: 'shared', name: 'Shared with you', projects: listed.filter(row => isSharedProject(row)) },
    { id: 'teams', name: 'Teams', projects: listed.filter(inTeam) },
    ...(desktop && connections.length > 1 ? [{ id: 'local', name: 'This Mac', projects: rows.filter(row => row.connection.id === 'local') }] : []),
    // Each server's own list, its copy of a same-named project included (All shows this Mac's).
    ...(desktop ? connections.filter(connection => connection.id !== 'local').map(connection => ({ id: `server:${connection.id}`, name: connection.name || 'Server', server: true, isMachine: connection.kind === 'ssh', projects: rows.filter(row => row.connection.id === connection.id) })) : []),
  ].filter(item => item.id === 'all' || item.projects.length > 0)
  const openTab = tabs.find(item => item.id === tab) ?? tabs[0]
  const tabRows = openTab.projects.filter(matches).sort(openTab.id === 'recent' ? byRecent : (a, b) => a.name.localeCompare(b.name))
  // A network is named as in this Mac's connections ("Example Company"), not by its host name.
  const networkName = (value: string) => {
    const host = value.replace(/^https?:\/\//, '').replace(/\/.*$/, '')
    if (!host) return ''
    return connections.find(connection => connection.id !== 'local' && connection.server && connection.server.includes(host))?.name || value
  }
  const teamNetworkOf = (project: typeof rows[number]) =>
    networkName(project.team_live?.network?.trim() || project.shared_line?.split(' · ').slice(1).find(part => /\./.test(part)) || '')
  // A row's owner (shown as an initial and name) and its grey line, without what the open tab already says (owner,
  // 27 Nov mockup v2): no "Team member" in Teams, no network in Teams (its heading names it) or a server's tab.
  const lineFor = (project: typeof rows[number]) => {
    const teams = openTab.id === 'teams'
    // On the Mac a server project's cloud names its server (#4331), so the grey line does not repeat it.
    const network = teams || openTab.id.startsWith('server:') ? '' : teamNetworkOf(project) || (desktop ? '' : placeName(project.connection))
    if (isSharedProject(project)) {
      // A Team copy on this Mac is owned by this Mac's own account ("default"); its share line names the real owner.
      const fromLine = project.shared_line?.startsWith('Shared by ') ? project.shared_line.slice('Shared by '.length).split(' · ')[0]?.trim() : ''
      const owner = project.owner_name?.trim()
      const by = fromLine || (owner && owner !== 'default' ? owner : '')
      const theirMac = project.shared_line?.includes('On their Mac') ? 'their Mac' : ''
      // A shared project kept on this Mac is a Team copy: you joined its Team.
      const member = !teams && (Boolean(project.team_live) || project.connection.id === active)
      return { by, line: [member ? 'Team member' : '', theirMac, network].filter(Boolean).join(' · ') }
    }
    return { by: teams ? 'yours' : '', line: project.team_live && !teams ? ['Team', network].filter(Boolean).join(' · ') : network }
  }
  // The Teams tab groups projects under their Team: its name, where it runs, how many people and projects.
  const teamGroups = () => {
    const byTeam = new Map<string, { id: string; name: string; network: string; people: number; projects: typeof rows }>()
    for (const project of tabRows) {
      const network = teamNetworkOf(project)
      const name = project.team_live?.name?.trim() || (network ? `Teams on ${network}` : 'Your Teams')
      const id = `team:${name}|${network}`
      const group = byTeam.get(id) ?? { id, name, network, people: 0, projects: [] }
      group.people = Math.max(group.people, project.team_live?.people?.length ?? 0)
      group.projects.push(project)
      byTeam.set(id, group)
    }
    return [...byTeam.values()].map(group => ({ ...group, meta: [group.people ? `${group.people} ${group.people === 1 ? 'person' : 'people'}` : '', `${group.projects.length} ${group.projects.length === 1 ? 'project' : 'projects'}`].filter(Boolean).join(' · ') }))
  }
  const directoryGroups: Array<{ id: string; name: string; projects: typeof rows; network?: string; meta?: string }> =
    openTab.id === 'all' ? allGroups : openTab.id === 'teams' ? teamGroups() : [{ id: openTab.id, name: '', projects: tabRows }]
  // Same snapshots as the sidebar, never open a project or load its chats for a row.
  const activityByKey = new Map<string, { waiting: boolean; working: boolean; last: number }>()
  for (const connection of connections) {
    const remote = current ? state.activity[connection.id] : undefined
    const sessions = connection.id === active ? activeSessions
      : remote?.status === 'connected' && !unreachable(connection) ? remote.sessions : []
    for (const session of sessions) {
      if (!session.crew_project_id) continue
      const key = connectedProjectKey(connection.id, 'crew', session.crew_project_id)
      const summary = activityByKey.get(key) ?? { waiting: false, working: false, last: 0 }
      summary.waiting ||= runtimeNeedsUserInput(session)
      summary.working ||= hasActiveSessionWork(session)
      summary.last = Math.max(summary.last, Date.parse(session.last_activity || '') || 0)
      activityByKey.set(key, summary)
    }
  }
  const needsInput = (row: typeof rows[number]) => activityByKey.get(keyFor(row))?.waiting
  const needsCount = directoryGroups.reduce((count, group) => count + group.projects.filter(needsInput).length, 0)
  const groups = needsOnly
    ? directoryGroups.map(group => ({ ...group, projects: group.projects.filter(needsInput) }))
    : directoryGroups
  const now = Date.now()
  const unavailable = connections.filter(connection => connection.id !== active && inventory[connection.id]?.status && inventory[connection.id]?.status !== 'connected')
  const loadingPlaces = connections.filter(connection => connection.id !== active && !inventory[connection.id]?.status)
  // No projects anywhere: the welcome card above says so, so no search box or empty list (owner, 7 Dec).
  const nothingYet = rows.length === 0 && !normalizedQuery
  return <div aria-label="Project directory" className="space-y-4">
    {!nothingYet && <div className="flex flex-wrap items-center gap-2">
      <label className="flex min-w-40 flex-1 items-center gap-2 rounded-lg border border-border bg-card px-3 focus-within:ring-2 focus-within:ring-ring">
        <Search className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
        <input type="search" aria-label="Search projects" value={query} onChange={event => setQuery(event.target.value)} placeholder={desktop && connections.length > 1 ? 'Search projects or machines…' : 'Search projects…'} className="h-9 min-w-0 flex-1 bg-transparent text-sm outline-none" />
      </label>
      <button type="button" aria-pressed={needsOnly} onClick={() => {
        console.info('[PROJECTS] event=needs_filter', { enabled: !needsOnly, count: needsCount, connection: active })
        setNeedsOnly(!needsOnly)
      }} className="h-9 rounded-lg border border-border bg-card px-3 text-sm hover:bg-muted aria-pressed:border-primary aria-pressed:text-primary">
        Needs you · {needsCount}
      </button>
    </div>}
    {tabs.length > 2 && <div role="tablist" aria-label="Show projects" className="-mt-1 flex gap-1 overflow-x-auto border-b border-border">
      {tabs.map(item => <button key={item.id} type="button" role="tab" aria-selected={item.id === openTab.id} onClick={() => setTab(item.id)}
        className={`flex shrink-0 items-center gap-1 whitespace-nowrap rounded-t-md border border-b-0 px-2.5 py-1.5 text-xs focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${item.id === openTab.id ? 'border-border bg-card font-medium text-foreground' : 'border-transparent text-muted-foreground hover:text-foreground'}`}>
        {'server' in item && item.server && (item.isMachine ? <Server className="h-3.5 w-3.5" aria-hidden="true" /> : <Cloud className="h-3.5 w-3.5" aria-hidden="true" />)}{item.name}<span className="text-muted-foreground">{item.projects.length}</span>
      </button>)}
    </div>}
    {groups.filter(group => group.projects.length > 0).map(group => <section key={group.id} aria-label={group.name || openTab.name}>
      {group.name && (group.meta !== undefined
        ? <h2 className="flex min-w-0 items-center gap-2 px-1 pb-1.5 pt-1 text-sm font-semibold">
            <span className="truncate">{group.name}</span>
            <span className="flex shrink-0 items-center gap-1 text-xs font-normal text-muted-foreground">
              {group.network && <><Cloud className="h-3.5 w-3.5 text-primary/80" aria-hidden="true" />{group.network} · </>}{group.meta}
            </span>
          </h2>
        : <h2 className="px-1 pb-1.5 text-xs font-medium text-muted-foreground">{group.name} <span>· {group.projects.length}</span></h2>)}
      <ul className="divide-y divide-border rounded-xl border border-border bg-card text-card-foreground">
        {group.projects.map(project => {
          const key = keyFor(project)
          const pinned = pinnedKeys.has(key)
          const { by, line: detail } = lineFor(project)
          // The same cloud as the sidebar (#4331): a server project, hover says where it runs and your role.
          const cloud = desktop && project.connection.id !== 'local' ? serverLineFor(project, project.connection) : ''
          const macStatus = project.where === 'mac'
            ? [project.mac?.name || 'On a Mac', project.mac?.online === false ? 'Mac off' : macCrewStateText(project.state)].filter(Boolean).join(' · ')
            : ''
          const summary = activityByKey.get(key)
          const offline = unreachable(project.connection) || project.mac?.online === false
          const status = summary?.waiting ? 'Needs you' : offline ? 'Offline' : summary?.working ? 'Working' : ''
          const minutes = summary?.last ? Math.max(0, Math.floor((now - summary.last) / 60000)) : null
          const elapsed = minutes === null ? '' : minutes < 1 ? 'Just now' : minutes < 60 ? `${minutes}m`
            : minutes < 1440 ? `${Math.floor(minutes / 60)}h` : `${Math.floor(minutes / 1440)}d`
          const place = desktop && project.connection.id === 'local' ? 'This Mac'
            : cloud && project.connection.kind !== 'ssh' ? project.connection.name : ''
          const subtitle = [place, by && by !== 'yours' ? `From ${by}` : by, detail].filter(Boolean).join(' · ')
          return <li key={key} data-theme-row="project" className="group/crew flex min-w-0 items-center gap-1 rounded-lg px-2 hover:bg-muted">
            <button type="button" aria-label={project.name} title={project.name} onClick={() => open(project)} className="flex min-w-0 flex-1 items-center gap-3 rounded-md px-1 py-3 text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
              <Folder aria-hidden="true" className="hidden h-4 w-4 shrink-0 text-muted-foreground sm:block" />
              <span className="min-w-0 flex-1">
                <span className="block truncate text-sm font-semibold">{project.name}</span>
                <span className="flex min-w-0 items-center gap-1 text-xs text-muted-foreground" title={[subtitle, macStatus].filter(Boolean).join(' · ')}>
                  {cloud && (project.connection.kind === 'ssh' ? <SSHMachineBadge name={project.connection.name} title={cloud} color={project.connection.accent_color} size="directory" /> : <span role="img" aria-label={cloud} title={cloud} className="inline-flex shrink-0 text-primary/80"><Cloud className="h-3.5 w-3.5" aria-hidden="true" /></span>)}
                  {subtitle && <span className="truncate">{subtitle}</span>}
                </span>
              </span>
              <span className="flex shrink-0 flex-col items-end gap-0.5 text-xs text-muted-foreground sm:flex-row sm:items-center sm:gap-4">
                {status && <span className={status === 'Needs you' ? 'font-medium text-primary' : status === 'Working' ? 'text-info' : ''}>{status}</span>}
                {summary && elapsed && <time className="tabular-nums" dateTime={new Date(summary.last).toISOString()} title={new Date(summary.last).toLocaleString()}>{elapsed}</time>}
              </span>
            </button>
            {canPin && <button type="button" onClick={() => setPinned(key, !pinned)} title={pinned ? 'Unpin from sidebar' : 'Pin to sidebar'} aria-pressed={pinned} aria-label={`${pinned ? 'Unpin' : 'Pin'} ${project.name}`}
              className={`grid h-8 w-8 shrink-0 place-items-center rounded-md hover:bg-background focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring max-md:h-10 max-md:w-10 ${pinned ? 'text-primary' : 'text-muted-foreground [@media(hover:hover)]:opacity-0 group-hover/crew:opacity-100 group-focus-within/crew:opacity-100'}`}>
              <Pin aria-hidden="true" className={`h-4 w-4 ${pinned ? 'fill-current' : ''}`} />
            </button>}
            {!desktop && project.where === 'mac' && project.owned_by_caller !== false && <PinnedCrewOrderMenu name={project.name} onRemoveOnlineCopy={() => removeOnlineCopy(project)} />}
          </li>
        })}
      </ul>
    </section>)}
    {children}
    {loadingPlaces.length > 0 && <p role="status" className="text-xs text-muted-foreground">Loading {loadingPlaces.map(connection => connection.name).join(', ')}…</p>}
    {unavailable.map(connection => inventory[connection.id]?.status === 'sign_in'
      ? <button key={connection.id} type="button" className="block text-xs text-muted-foreground underline" onClick={() => openConnectedServers(connection.server)}>{connection.name} · Sign in again</button>
      : <button key={connection.id} type="button" className="block text-xs text-muted-foreground underline" onClick={() => void state.refresh(true)}>{connection.name} unavailable · Retry</button>)}
    {!nothingYet && !groups.some(group => group.projects.length > 0) && !children && loadingPlaces.length === 0 &&
      <div className="space-y-2 rounded-lg border border-border bg-card p-4 text-sm text-muted-foreground">
        <p>{needsOnly ? 'No projects need your input in this view.' : normalizedQuery ? 'No matching projects.' : 'No projects yet.'}</p>
        {normalizedQuery && <button type="button" className="underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring" onClick={() => setQuery('')}>Clear search</button>}
      </div>}
    {(directoryError || filterError) && <p role="alert" className="text-sm text-destructive">{directoryError || filterError}</p>}
  </div>
}

// The left menu reads a project's agents elsewhere at most this often; the open project reads its own every 15 s.
const ELSEWHERE_FRESH_MS = 30_000

/** Each expanded Crew loads its own admitted chats, including on other connections. */
function ExpandableCrew({ account, projectId, connectionId, macCopy, selected, initialOpen, children }: { account: string; projectId: string; connectionId: string; macCopy?: boolean; selected: boolean; initialOpen: boolean; children: (expanded: boolean, onToggle: () => void, activityLabel?: string, activityTitle?: string, expand?: () => void, onPrefetchDefault?: () => void) => ReactNode }) {
  const key = sidebarExpansionKey(connectedWorkHistoryScope(account), 'crew', connectionId, projectId)
  const saved = useSidebarExpansionStore(state => state.expanded[key])
  const toggle = useSidebarExpansionStore(state => state.toggle)
  const expanded = saved ?? initialOpen
  // Opening a project shows its agents; they stay open when another project is opened, and the caret closes them
  // (owner, 10 Nov, reaffirmed 29 Nov), so several projects' agents can be open at once.
  const selectedRef=useRef<HTMLDivElement>(null)
  const activeNative=useTerminalConversationSelection(state=>state.selection?.agent.id)
  const activeAgent=useChatStore(state=>state.activeTabId)
  useEffect(()=>{if(!selected)return;const box=selectedRef.current,viewport=box?.closest<HTMLElement>('[data-sidebar-project-scroll]');if(box&&viewport)revealSidebarTarget(box,viewport)},[selected,projectId,activeAgent,activeNative,saved])
  useEffect(() => { if (selected && saved !== true) toggle(key, false) }, [selected,activeAgent,activeNative]) // eslint-disable-line react-hooks/exhaustive-deps
  const [loadedChats, setLoadedChats] = useState<{ identity: number; chats: AgentProfileSideChat[] }>({ identity: captureChatIdentity(), chats: [] })
  const chats = isChatIdentityCurrent(loadedChats.identity) ? loadedChats.chats : []
  const liveProjectId = useCrewAgentsStore(state => state.projectId)
  const restoringTabs = useCrewAgentsStore(state => state.restoringTabs)
  const [failed, setError] = useState(false)
  const userId = useAuthStore(state => state.user?.id ?? 'local')
  const tabScope = sidebarTabScope(connectionId, userId, 'work', projectId)
  const restoredKeys = useRestoredSidebarTabs(state => state.get(tabScope))
  const restored = !!restoredKeys
  const activity = useConnectedWorkStore(state => isChatIdentityCurrent(state.identity) ? state.activity[connectionId]?.sessions : undefined)
  // The active-session cache is already refreshed for the current connection, including outside the desktop app.
  // Keep observing it while collapsed; no need to open/load the project's chat list to know it is working.
  const localSessions = useChatStore(state => state.activeSessionsCache)
  const sessions = (connectionId === getRawActiveWorkspaceId() ? localSessions : activity || [])
    .filter(session => session.crew_project_id === projectId)
  const running = sessions.some(hasActiveSessionWork)
  const ownActivityLabel = running ? 'Running' : sessions.some(runtimeNeedsUserInput) ? 'Needs your input' : undefined
  // Only the person's own work: teammates' agents are in the Monitor's Team view (PLAT-746-926).
  const activityLabel = ownActivityLabel
  // This network's chat changes arrive as live notices; another network's list is checked every minute.
  const here = connectionId === getRawActiveWorkspaceId()
  const developerMode = useDeveloperMode()
  const [reload, setReload] = useState(0)
  useEffect(() => {
    if (!expanded || !here) return
    const refresh = (event: Event) => {
      if ((event as CustomEvent).detail?.projectId === projectId) setReload(value => value + 1)
    }
    window.addEventListener('archive-removed', refresh)
    return () => window.removeEventListener('archive-removed', refresh)
  }, [expanded, here, projectId])
  useLiveRefetch(() => setReload(value => value + 1), { kinds: ['sessions', 'crew_panel'], project: projectId, fallbackMs: 60_000, minIntervalMs: 5_000, enabled: expanded && here })
  useEffect(() => {
    if (!expanded) return
    let cancelled = false
    let timer: number | undefined
    const identity = captureChatIdentity()
    // A list request already in flight at creation can still return the old rows.
    // Preserve just the additions since that read; the next read is authoritative.
    let additions: AgentProfileSideChat[] = []
    let read = 0
    const onCreated = (event: Event) => {
      const detail = (event as CustomEvent<ProjectChatCreated>).detail
      if (detail?.projectId !== projectId || detail.connectionId !== connectionId || detail.identity !== identity || !isChatIdentityCurrent(identity)) return
      additions = withCreatedChats(additions, [detail.chat])
      setLoadedChats(previous => ({ identity, chats: withCreatedChats(previous.identity === identity ? previous.chats : [], [detail.chat]) }))
      console.info('[LEFT_MENU] event=chat_created', { project: projectId, connection: connectionId, conversation: detail.chat.conversation_key })
    }
    window.addEventListener(projectChatCreated, onCreated)
    const stopOnRefusal = (status?: number) => {
      if (status === 401 || status === 403 || status === 404 || status === 422) {
        setLoadedChats({ identity, chats: [] })
        if (timer !== undefined) window.clearInterval(timer)
        timer = undefined
      }
    }
    const load = async () => {
      const generation = ++read
      additions = []
      try {
        const current = connectionId === getRawActiveWorkspaceId()
        let result: AgentProfileSideChat[]
        if (current) result = await listProjectSideChats('work', projectId, true, reload > 0)
        else {
          const base = connectionId === 'local' ? getLocalApiBaseUrl() : `${getDesktopApiBaseUrl()}/api/connections/${connectionId}`
          const response = await fetch(`${base}/api/agent-profiles/work/side-chats?project_id=${encodeURIComponent(projectId)}&with_default=1`, { headers: { Authorization: `Bearer ${getAuthToken() || ''}` }, signal: AbortSignal.timeout(15000) })
          if (!response.ok) {
            throw Object.assign(new Error('Chats unavailable'), { status: response.status })
          }
          result = await response.json()
        }
        // A failed Team read leaves the person's own agents listed (owner, 11 Nov: a Team failure hid them all), and
        // keeps the teammates' agents last read, so they do not drop out and come back (owner, 20 Nov).
        const teammates = await teamSideChats('work', projectId, connectionId).catch(() => undefined)
        // The agents that run online, on a machine or on this Mac are in the same list as when the project is open, so
        // switching projects doesn't move the menu (owner, 10 Dec).
        const show = (elsewhere: AgentProfileSideChat[]) => {
          if (cancelled || generation !== read || !isChatIdentityCurrent(identity)) return
          const confirmed = additions
          setLoadedChats(previous => {
            const kept = teammates ?? (previous.identity === identity ? previous.chats.filter(chat => chat.conversation_key.includes(':team:')) : [])
            const rows = [...withCreatedChats(Array.isArray(result) ? result : [], confirmed), ...kept, ...elsewhere]
            return { identity, chats: rows.filter((row, index) => rows.findIndex(other => other.conversation_key === row.conversation_key) === index) }
          })
          setError(false)
        }
        show(lastAgentsElsewhere('work', projectId))
        const elsewhere = await agentsElsewhere('work', projectId, ELSEWHERE_FRESH_MS).catch(() => undefined)
        if (elsewhere) show(elsewhere)
      } catch (cause) {
        const status = (cause as { response?: { status?: number }; status?: number } | null | undefined)?.response?.status
          ?? (cause as { status?: number } | null | undefined)?.status
        if (cancelled || generation !== read || !isChatIdentityCurrent(identity)) return
        stopOnRefusal(status)
        setError(true)
      }
    }
    void load()
    timer = here ? undefined : window.setInterval(() => { if (!document.hidden) void load() }, 60_000)
    return () => { cancelled = true; window.removeEventListener(projectChatCreated, onCreated); if (timer !== undefined) window.clearInterval(timer) }
  }, [expanded, projectId, connectionId, here, reload])
  const open = (chat: AgentProfileSideChat) => {
    // A teammate's agent: open the project and let its strip open the agent once it has read its list.
    if (chat.can_write === false && connectionId === getRawActiveWorkspaceId()) {
      queueTeammateAgent({ projectId, key: chat.conversation_key, owner: chat.tab_owner_id })
      openAppProduct({ surface: 'work', id: projectId })
      window.dispatchEvent(new Event('close-app-sidebar'))
      return
    }
    // A project on another connection opens in place too (#3383): its requests go to its own server.
    const existing = Object.values(useChatStore.getState().chatTabs).find(tab => matchesWorkConversation(tab, 'work', projectId, chat.conversation_key))
    if (chat.online_project && !existing) {
      // It runs elsewhere, so the project's link can't name it: the project opens, then its strip opens the agent.
      queueTeammateAgent({ projectId, key: chat.conversation_key })
      openProjectInPlace(connectionId, { surface: 'work', id: projectId }, 'left_menu_chat')
      window.dispatchEvent(new Event('close-app-sidebar'))
      return
    }
    const agent = chat.is_default_agent || chat.can_write === false ? undefined : workConversationAgent(chat.conversation_key)
    const route = { surface: 'work' as const, id: projectId, agent }
    if (existing && (chat.online_project || useProductSurfaceStore.getState().selectedWorkProjectId === projectId)) openAgentTab(existing.tabId)
    else openProjectInPlace(connectionId, route, 'left_menu_chat')
    window.dispatchEvent(new Event('close-app-sidebar'))
  }
  // Keys of shared server agents listed right now: own rows get the Team mark, a teammate's row gives way to the shared row.
  const [sharedRows, setSharedRows] = useState<Record<string, string[]>>({})
  const reportRows = useCallback((connection: string | undefined, project: string, tabs: string[]) => {
    const scope = JSON.stringify([connection, project])
    setSharedRows(rows => {
      if (!tabs.length && !rows[scope]) return rows
      const next = {...rows}
      if (tabs.length) next[scope] = tabs.map(tab => workConversationKey(project, tab))
      else delete next[scope]
      return next
    })
  }, [])
  const sharedKeys = new Set<string>()
  for (const chat of chats) {
    const remote = chat.online_project
    if (remote?.kind && remote.kind !== 'online') continue
    const scope = JSON.stringify([remote?.connection ?? (here ? undefined : connectionId), remote?.id ?? projectId])
    if (sharedRows[scope]?.includes(chat.conversation_key)) sharedKeys.add(chat.conversation_key)
  }
  const teammateHidden = chats.filter(chat => chat.can_write === false && sharedKeys.has(chat.conversation_key)).length
  const ownMarked = sharedKeys.size - teammateHidden
  useEffect(() => {
    if (ownMarked || teammateHidden) console.info('[PROJECT_AGENT] event=shared_rows_merged', {project: projectId, connection: connectionId, own_marked: ownMarked, teammate_hidden: teammateHidden})
  }, [connectionId, projectId, ownMarked, teammateHidden])
  const own = chats.filter(chat => chat.can_write !== false)
  const teammateChats = chats.filter(chat => chat.can_write === false)
  // Use the matching tab's latest server-confirmed preference when switching from the live list back to this one.
  const openPins = useChatStore(useShallow(state => {
    const result: Record<string, boolean | undefined> = {}
    if (!here || own.length === 0) return result
    const tabs = Object.values(state.chatTabs)
    for (const chat of own) {
      const tab = tabs.find(tab => matchesWorkConversation(tab, 'work', projectId, chat.conversation_key))
      if (tab) result[chat.conversation_key] = tab.metadata?.agentProfileTabPinned
    }
    return result
  }))
  const orderedOwn = [...own.filter(chat => chat.is_default_agent), ...own.filter(chat => !chat.is_default_agent)]
  const source = sidebarAgentSource(selected, here, liveProjectId === projectId, restoringTabs, chats.length > 0, restored)
  const live = source === 'live'
  const { shown, hidden, closedAgents, error } = sidebarRows(orderedOwn, openPins, source, failed, restoredKeys)
  const preferences = { account, connection: connectionId }
  useEffect(() => {
    if (expanded) reportClientEvent('project_menu_listed', {
      project: projectId,
      // The server accepts 64 characters. Even two 10-digit array lengths fit.
      detail: `agent_source=${source},h=${Number(here)},s=${Number(!!selected)},r=${Number(restored)},f=${Number(failed)},l=${chats.length},c=${closedAgents.length}`,
    })
  }, [selected, expanded, source, projectId, here, restored, failed, chats.length, closedAgents.length])
  const toLoadedRow = (chat: AgentProfileSideChat, sidebarHidden: boolean, sidebarOrder: number): CrewAgentRow => ({
    tabId: chat.conversation_key,
    key: chat.conversation_key,
    name: chat.name || 'Agent',
    isDefault: !!chat.is_default_agent,
    forkedFrom: chat.forked_from,
    worker: chat.worker,
    sidebarHidden,
    sidebarOrder,
    lastMessageAt: chat.last_message_at,
    place: chat.machine_name || chat.online_project?.kind === 'ssh' ? 'ssh' : chat.online_project?.kind === 'mac' ? 'laptop' : chat.online_project ? 'server' : chat.chat_location === 'mac' ? 'mac' : undefined,
    placeLabel: chat.machine_name || chat.online_project?.machineName,
    space: chat.online_project?.space,
    ownerId: chat.can_write === false ? (chat.tab_owner_id || 'teammate') : undefined,
    owner: chat.can_write === false ? (chat.tab_owner_name || 'Teammate') : undefined,
    sessionId: chat.session_id,
    session: sessions.find(item => item.session_id === chat.session_id),
    provider: chat.provider,
    remote: !here,
    onOpen: () => open(chat),
    onPrefetch: !here ? () => {
      void warmRemoteWorkSession(CREW_PRODUCT, projectId, 'hover').then(session => {
        if (chat.session_id) void prefetchRemoteChatHistory(chat.session_id, connectionId, session?.workspacePath)
      })
    } : undefined,
  })
  const loaded: SidebarLoadedAgents | undefined = live ? undefined : {
    agents: [
      ...shown.map((chat, index) => toLoadedRow(chat, false, index)),
      ...hidden.map((chat, index) => toLoadedRow(chat, true, shown.length + index)),
      ...teammateChats.map((chat, index) => toLoadedRow(chat, false, shown.length + hidden.length + index)),
    ],
    closed: closedAgents.map((chat, index): CrewClosedAgent => ({
      key: chat.conversation_key,
      name: chat.name || 'Agent',
      forkedFrom: chat.forked_from,
      worker: chat.worker,
      sidebarHidden: false,
      sidebarOrder: index,
      open: async () => open(chat),
    })),
    error,
    local: here,
    connectionId,
  }
  const prefetchDefault = !here ? () => {
    const defaultSessionId = own.find(chat => chat.is_default_agent)?.session_id
    void warmRemoteWorkSession(CREW_PRODUCT, projectId, 'hover').then(session => {
      if (defaultSessionId) void prefetchRemoteChatHistory(defaultSessionId, connectionId, session?.workspacePath)
    })
  } : undefined
  return <div ref={selectedRef} className={expanded ? 'mt-2.5 pb-1 first:mt-0 last:pb-0' : undefined}>
    {children(expanded, () => toggle(key, initialOpen), activityLabel, undefined, () => { if (!expanded) toggle(key, initialOpen) }, prefetchDefault)}
    {expanded && <SidebarCrewAgents sharedKeys={sharedKeys} projectId={projectId} selected={selected} preferences={preferences} loaded={loaded} sharedRows={
      connectionId === 'local' && hasDesktopConnections()
        ? <LinkedProjectAgents reportRows={reportRows} key={key} project={projectId} />
        // A Mac project's online copy has no online agents of its own to share; don't ask for them.
        : macCopy ? null : <ProjectAgents reportRows={reportRows} key={key} project={projectId} connection={here ? undefined : connectionId} />} beforeArchive={<>
      {developerMode && <SidebarProjectWorkflows preferences={preferences} projectId={projectId} connection={here ? undefined : connectionId} />}
      <SidebarProjectDashboards preferences={preferences} projectId={projectId} connection={here ? undefined : connectionId} />
    </>} />}
  </div>
}

