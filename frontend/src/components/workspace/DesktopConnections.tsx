import { ownsSidebarProject } from './sidebarMenuProjects'
import { remoteProjectConnection } from '../../utils/remoteSessions'
import { useAuthStore } from '../../stores/useAuthStore'
import { sidebarAgentSource, sidebarRows, sidebarTabScope, useRestoredSidebarTabs } from './sidebarAgentSource'
import { requestSidebarProjectAction, type SidebarProjectAction } from '../../products/work/sidebarProjectActions'
import { sidebarAgentLists } from './sidebarAgentLists'
import { sidebarChats } from './sidebarChats'
import { sidebarRefused } from '../../products/work/sidebarRead'
import { admitted, reading, unavailable, SidebarListNotice, useSidebarIdentity, useSidebarFailureLog, type SidebarList } from './sidebarData'
import { projectChatCreated, withCreatedChats, type ProjectChatCreated } from '../../products/work/sideChatListCache'
import { useCapabilitiesStore } from '../../stores/useCapabilitiesStore'
import { useTerminalConversationSelection } from '../../products/work/terminalConversationSelection'
import { useSidebarToolTabsStore } from '../../products/work/sidebarToolTabs'
import { AddPreviewTabDialog } from '../../products/work/SidebarToolTabCanvas'
import { revealSidebarTarget } from '../../utils/sidebarProjectOrder'
import { teamSideChats } from '../../products/work/teamApi'
import { queueTeammateAgent } from '../../products/work/openTeammateAgent'
import { agentsElsewhere, lastAgentsElsewhere } from '../../products/work/agentsElsewhere'
import { matchesWorkConversation, workConversationAgent, workConversationKey } from '../../utils/workConversationKey'
import { openAgentTab } from '../../utils/openAgentTab'
import { agentApi } from '../../services/api'
import type { AgentProfileSideChat } from '../../services/api-types'
import { openAppProduct } from '../../utils/appNavigation'
import { openProjectInPlace } from '../../utils/openProjectInPlace'
import { useProductSurfaceStore } from '../../stores/useProductSurfaceStore'
import { productRoutePath } from '../../utils/productRoutes'
import { useLiveRefetch } from '../../hooks/useLiveRefetch'
import { connectedWorkHistoryScope, connectedWorkOwner } from '../../stores/useProjectMenuHistoryStore'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'
import { desktopLabels } from '../../utils/desktopPlatform'
import { Fragment, useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore, type ReactNode } from 'react'
import { hasDesktopConnections, useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { SidebarProjectRow, openSidebarProject } from './SidebarServerGroup'
import { macCrewStateText } from './macCrews'
import { useCrewAgentsStore, type CrewAgentRow, type CrewClosedAgent } from '../chat/AgentCard'
import { ownerShortName } from '../chat/chatTabName'
import { SidebarCrewAgents, type SidebarLoadedAgents } from './SidebarCrewAgents'
import { SidebarProjectDashboards } from './SidebarProjectDashboards'
import { LinkedProjectAgents, ProjectAgents } from '../../products/work/ProjectAgents'
import { SidebarProjectWorkflows } from './SidebarProjectWorkflows'
import { useDeveloperMode } from '../../products/work/useDeveloperTools'
import { SectionLinkPromptDialog, type SectionLinkPromptState } from './SectionLinkPromptDialog'
import { executeSectionLinkOperations, linkAllProjectsInSection, prepareSectionLinkCandidates, prepareSectionUnlinkCandidates, unlinkAllProjectsInSection, type SectionProjectRef } from './sectionProjectLinking'
import { useSidebarExpansionStore, sidebarExpansionKey } from '../../stores/useSidebarExpansionStore'
import { runtimeNeedsUserInput } from '../../utils/runtimeActivity'
import { hasActiveSessionWork } from '../../utils/activitySessions'
import { useChatStore } from '../../stores/useChatStore'
import { useShallow } from 'zustand/react/shallow'
import { takeTabPinCost, workTabPins } from '../../stores/workTabPins'
import { CREW_PRODUCT } from '../../products/work/projectProduct'
import { warmRemoteWorkSession } from '../../products/work/workSessions'
import { prefetchRemoteChatHistory } from '../../products/work/remoteWarmup'
import { reportClientEvent } from '../../services/clientEvents'
import { consumeTrackedCreatedProject, hasPendingTrackedCreatedProjects } from './WorkspaceProjectsProvider'
import { useSidebarInventory, type SidebarProject } from './useSidebarInventory'
import { SidebarProjectDirectory } from './SidebarProjectDirectory'
import { SidebarNavigation } from './SidebarNavigation'

const MAX_PINNED_REMOTE_WARMUP = 6
const PINNED_REMOTE_WARMUP_DELAY_MS = 400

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
  const menuIdentity = useSidebarIdentity()
  const model = useSidebarInventory(account, projects, directory)
  const { active, desktop, rows, keyFor, rowsByKey, pinnedRows, pinnedKeys, resolvedSections,
    sectionMenuOptions, sectionByProjectKey, isOpenProject, unreachable, serverLineFor, refresh } = model
  const { canPin, setPinned, movePinned, deleteSection, assignProjectToSection } = model.history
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
        void refresh()
      })
      .catch(() => {
        useChatStore.getState().addToast('Could not remove the online copy. Try again.', 'error')
      })
  }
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
      onDeleteProject={(here && crew && project.mode === 'builder' && ownsSidebarProject(project) && !(!desktop && where === 'mac')) ? fromCrew('delete') : undefined}
      onRemoveOnlineCopy={!desktop && crew && where === 'mac' && ownsSidebarProject(project) ? () => removeOnlineCopy(project) : undefined}
      stateLine={where === 'mac' ? macCrewStateText(crewState) : undefined} offline={(where === 'mac' && mac?.online === false) || unreachable(connection)} onMac={where === 'mac' ? (mac?.online ? 'on' : 'off') : undefined} machineKind={where === 'mac' ? mac?.machine_kind : undefined} machineName={where === 'mac' ? mac?.name : undefined}
      onOpen={() => {
        // Opening a project shows its agents here too, wherever it lives (owner, 10 Nov).
        expand?.()
        open(project)
      }} />
    return crew
      ? <ExpandableCrew key={JSON.stringify([menuIdentity, account, active, key])} account={account} projectId={project.id} connectionId={connection.id} macCopy={where === 'mac'} selected={isOpenProject(project)} initialOpen={pinnedShortcut || isOpenProject(project)}>{row}</ExpandableCrew>
      : <Fragment key={key}>{row()}</Fragment>
  }

  if (directory) {
    return <SidebarProjectDirectory model={model} open={open} removeOnlineCopy={removeOnlineCopy}>{children}</SidebarProjectDirectory>
  }
  return <SidebarNavigation model={model} top={top} renderProject={renderProject}
    creatingSection={creatingSection} setCreatingSection={setCreatingSection}
    newSectionName={newSectionName} setNewSectionName={setNewSectionName}
    assignProjectWithLinkPrompt={assignProjectWithLinkPrompt} setPinnedWithLinkPrompt={setPinnedWithLinkPrompt}
    linkAllInExistingSection={linkAllInExistingSection} requestDeleteSection={requestDeleteSection}>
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
  </SidebarNavigation>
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
  const [list, setList] = useState<SidebarList<AgentProfileSideChat>>(() => reading())
  const [team, setTeam] = useState<SidebarList<AgentProfileSideChat>>(() => reading())
  const { chats, lists } = useMemo(() => sidebarAgentLists(list, team), [list, team])
  useSidebarFailureLog(projectId, 'teammates', team, connectionId)
  const failed = list.state === 'failed' || list.state === 'revoked'
  useSidebarFailureLog(projectId, 'agents', list, connectionId)
  const liveProjectId = useCrewAgentsStore(state => state.projectId)
  const restoringTabs = useCrewAgentsStore(state => state.restoringTabs)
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
    window.addEventListener('crew-agents-refresh', refresh)
    return () => {
      window.removeEventListener('archive-removed', refresh)
      window.removeEventListener('crew-agents-refresh', refresh)
    }
  }, [expanded, here, projectId])
  useLiveRefetch(() => setReload(value => value + 1), { kinds: ['sessions', 'crew_panel'], project: projectId, ignoreUnscopedSessions: true, fallbackMs: 60_000, minIntervalMs: 5_000, enabled: expanded && here })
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
      setList(previous => previous.state === 'revoked' ? previous : admitted(withCreatedChats(previous.rows, [detail.chat])))
      console.info('[LEFT_MENU] event=chat_created', { project: projectId, connection: connectionId, conversation: detail.chat.conversation_key })
    }
    window.addEventListener(projectChatCreated, onCreated)
    const load = async () => {
      const generation = ++read
      additions = []
      setList(previous => reading(previous))
      const current = () => !cancelled && generation === read && isChatIdentityCurrent(identity)
      try {
        const result = await sidebarChats(projectId, connectionId, reload > 0)
        if (!current()) return
        // Do not wait for Team to show own agents. A Team failure retains
        // only its own transient fallback and has its own retry notice.
        setTeam(previous => reading(previous))
        void teamSideChats('work', projectId, connectionId).then(rows => {
          if (current()) setTeam(admitted(rows))
        }, cause => {
          if (current()) setTeam(previous => unavailable(previous, cause))
        })
        // The agents that run online, on a machine or on this Mac are in the same list as when the project is open, so
        // switching projects doesn't move the menu (owner, 10 Dec).
        const show = (elsewhere: AgentProfileSideChat[]) => {
          if (cancelled || generation !== read || !isChatIdentityCurrent(identity)) return
          setList(admitted([...withCreatedChats(result, additions), ...elsewhere]))
        }
        // The elsewhere readers use the active workspace's bindings.
        if ((remoteProjectConnection(projectId) ?? getRawActiveWorkspaceId()) !== connectionId) { show([]); return }
        show(lastAgentsElsewhere('work', projectId))
        const elsewhere = await agentsElsewhere('work', projectId, ELSEWHERE_FRESH_MS).catch(() => undefined)
        if (elsewhere) show(elsewhere)
      } catch (cause) {
        if (!current()) return
        if (sidebarRefused(cause)) {
          setTeam(admitted<AgentProfileSideChat>([]))
          if (timer !== undefined) window.clearInterval(timer)
        }
        setList(previous => unavailable(previous, cause))
      }
    }
    void load()
    timer = here ? undefined : window.setInterval(() => { if (!document.hidden) void load() }, 60_000)
    return () => { cancelled = true; window.removeEventListener(projectChatCreated, onCreated); if (timer !== undefined) window.clearInterval(timer) }
  }, [expanded, projectId, connectionId, here, reload])
  const open = (chat: AgentProfileSideChat) => {
    // A teammate's agent: open the project (here or in place on its server connection) and let its strip open the exact chat.
    if (chat.can_write === false) {
      queueTeammateAgent({ projectId, key: chat.conversation_key, owner: chat.tab_owner_id })
      if (connectionId === getRawActiveWorkspaceId()) openAppProduct({ surface: 'work', id: projectId })
      else openProjectInPlace(connectionId, { surface: 'work', id: projectId }, 'left_menu_chat')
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
    const agent = chat.is_default_agent ? undefined : workConversationAgent(chat.conversation_key)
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
  const openPins = useChatStore(useShallow(state => expanded && here && own.length
    ? workTabPins(state.chatTabs, projectId, own.length) : undefined))
  useEffect(() => {
    if (!expanded || !here || !own.length) return
    const detail = takeTabPinCost()
    if (detail) reportClientEvent('project_menu_listed', { detail })
  }, [expanded, here, projectId, selected, own.length])
  const orderedOwn = [...own.filter(chat => chat.is_default_agent), ...own.filter(chat => !chat.is_default_agent)]
  const source = sidebarAgentSource(selected && (remoteProjectConnection(projectId) ?? getRawActiveWorkspaceId()) === connectionId, here, liveProjectId === projectId, restoringTabs, chats.length > 0, restored)
  const live = source === 'live'
  const { shown, hidden, closedAgents } = sidebarRows(orderedOwn, openPins ?? {}, source, failed, restoredKeys)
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
    icon: chat.icon,
    isDefault: !!chat.is_default_agent,
    forkedFrom: chat.forked_from, continuedFromMac: chat.continued_from_mac, continuedOnline: chat.continued_online,
    worker: chat.worker,
    sidebarHidden,
    sidebarOrder,
    lastMessageAt: chat.last_message_at,
    source: chat.source,
    place: chat.machine_name || chat.online_project?.kind === 'ssh' ? 'ssh' : chat.online_project?.kind === 'mac' ? 'laptop' : chat.online_project ? 'server' : chat.chat_location === 'mac' ? 'mac' : undefined,
    placeLabel: chat.machine_name || chat.online_project?.machineName,
    space: chat.online_project?.space,
    ownerId: chat.can_write === false ? (chat.tab_owner_id || 'teammate') : undefined,
    owner: chat.can_write === false ? (ownerShortName(chat.tab_owner_name || '') || 'Teammate') : undefined,
    coOwnerRead: chat.can_write === false && chat.co_owner_read === true ? true : undefined,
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
      forkedFrom: chat.forked_from, continuedFromMac: chat.continued_from_mac, continuedOnline: chat.continued_online,
      worker: chat.worker,
      sidebarHidden: false,
      sidebarOrder: index,
      open: async () => open(chat),
    })),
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
    {expanded && (failed || !live || team.state === 'failed' || team.state === 'revoked') && <SidebarListNotice lists={lists} retry={() => setReload(value => value + 1)} />}
    {expanded && list.state !== 'revoked' && <SidebarCrewAgents sharedKeys={sharedKeys} projectId={projectId} selected={selected} preferences={preferences} loaded={loaded} sharedRows={
      connectionId === 'local' && hasDesktopConnections()
        ? <LinkedProjectAgents reportRows={reportRows} key={key} project={projectId} />
        // A Mac project's online copy has no online agents of its own to share; don't ask for them.
        : macCopy ? null : <ProjectAgents reportRows={reportRows} key={key} project={projectId} connection={here ? undefined : connectionId} />} beforeArchive={<>
      <SidebarProjectWorkflows preferences={preferences} projectId={projectId} connection={here ? undefined : connectionId} showSection={developerMode} />
      <SidebarProjectDashboards preferences={preferences} projectId={projectId} connection={here ? undefined : connectionId} />
    </>} />}
  </div>
}
