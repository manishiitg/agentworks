import { markSidebarTabsRestored, sidebarTabScope } from '../../components/workspace/sidebarAgentSource'
import { ProjectAgentChat } from './ProjectAgents'
import { sendWorkspacePaneMessageToChat } from '../../utils/workspacePaneChat'
import { openProjectInPlace } from '../../utils/openProjectInPlace'
import { addExistingProjectRoutes } from './existingProjectRoutes'
import type { FolderProject } from './FolderChoice'
import { randomUUID } from '../../utils/randomUUID'
import { PerfProfiler } from '../../utils/frontendPerf'
// Pinnable left-menu pages (#6619).
import './pinnedPages'
import { registerRemoteProject, registerRemoteSession, remoteProjectConnection, setRemoteActivePaneProject } from '../../utils/remoteSessions'
import { doneQueuedTeammateAgent, queuedTeammateAgent, queueTeammateAgent } from './queuedTeammateAgent'
import { hasQueuedWorkSession, takeQueuedWorkSession } from './queuedWorkSession'
import { captureChatIdentity, isChatIdentityCurrent, onChatIdentityInvalidate } from '../../utils/chatIdentity'
import { TerminalConversation, TerminalConversationHeader, type ProjectChatStatus } from './TerminalConversation'
import { DirectAskChat } from './DirectAskChat'
import { closeTerminalConversation, useShownTerminalConversation } from './terminalConversationSelection'
import { SidebarToolTabCanvas, SidebarToolTabHeader } from './SidebarToolTabCanvas'
import { closeSidebarToolTab, useShownSidebarToolTab, useSidebarToolTabsStore, type SidebarToolTab } from './sidebarToolTabs'
import { isLocalPreviewWorkspace } from '../../components/workspace/previewEnvironment'
import { AgentRemovalDialog } from '../../components/chat/AgentRemovalDialog'
import { openCrewMacFoldersEvent } from '../../components/chat/ChatModeMenu'
import DiscoverSkillsDialog from '../../components/skills/DiscoverSkillsDialog'
import { chatForkedEvent } from '../../utils/forkChatTab'
import { matchesWorkConversation, workConversationKey, workOpeningAgentKey } from '../../utils/workConversationKey'
import { openAgentTab } from '../../utils/openAgentTab'
import { hydrateTabEvents } from '../../utils/sessionRestore'
import { useWorkflowRunNavigation } from './workflowRunNavigation'
import { LocalChatPicker, type ImportedLocalChat, type LocalChat } from './LocalChatPicker'
import { listenForProjectIntegrationNavigation } from '../../utils/projectIntegrationNavigation'
import { chatFilesNavigationEvent } from '../../components/workspace/chatFileNavigation'
import { setWorkspaceViewTarget } from '../../hooks/useWorkspaceViewTarget'
import { isMainProjectPage, openCrewAccess } from './MacSharedAgents'
import { closeWorkspaceChatTab } from '../../utils/closeWorkspaceChatTab'
import { useMobileViewport } from '../../hooks/useMobileViewport'
import { useWorkspaceReturn } from '../../hooks/useWorkspaceReturn'
import { currentProductRoute, productRoutePath, routeView } from '../../utils/productRoutes'
import { useProductUrlView } from '../../hooks/useProductUrlView'
import { replaceProductSelection } from '../../utils/productUrlNavigation'
import { writeWorkspaceViewPreference } from '../../utils/workspaceViewPreference'
import { isBrowserReload, resolveWorkInitialView } from './workInitialView'
import { useCallback, useDeferredValue, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { Loader2, Pin, X } from 'lucide-react'
import { useShallow } from 'zustand/react/shallow'
import ChatArea from '../../components/ChatArea'
import { ConversationImageRoot } from '../../components/ui/ConversationImageRoot'
import { ChatFilePaths, createChatFileLookup, resolveChatFilePaths } from '../../components/ui/chatFilePathLinks'
import { useThemePanelDefault } from '../../hooks/useThemePanelDefault'
import { useAppearanceStore } from '../../stores/useAppearanceStore'
import { useFilteredChatTabsWithoutDrafts } from '../../hooks/useChatTabsWithoutDrafts'
import { liveFeed } from '../../services/liveFeed'
import { ProjectsEntry } from '../../components/workspace/ProjectsEntry'
import { MobileCompanion, MobileWorkspaceHeader } from '../../components/workspace/MobileCompanion'
import { APP_PRODUCT_OPEN_EVENT, openAppProduct } from '../../utils/appNavigation'
import { REPORT_SELECTION_EVENT } from '../../components/workflow/reportDocuments'
import { GlobalHumanFeedbackPrompt } from '../../components/GlobalHumanFeedbackPrompt'
import { ModePresetBar } from '../../components/ModePresetBar'
import SchedulesPage from '../../components/SchedulesPage'
import AdminPages from '../../components/AdminPages'
import LlmModalHost from '../../components/topbar/LlmModalHost'
import { TopBarEntitySelector } from '../../components/topbar/TopBarEntitySelector'
import { UpdateProgressToast } from '../../components/UpdateProgressToast'
import api, { agentApi } from '../../services/api'
import type { ActiveSessionInfo, AgentProfileSideChat, PollingEvent } from '../../services/api-types'
import { agentIdentitySaved } from '../../utils/agentPurposeDraft'
import { clearSideChatListCache, listProjectSideChats, peekProjectSideChats, publishProjectChatCreated } from './sideChatListCache'
import { useWorkChatModels } from './useWorkChatModels'
import { useAppStore } from '../../stores/useAppStore'
import { useChatStore, waitForChatStoreHydration, type ChatTab } from '../../stores/useChatStore'
import { useModeStore } from '../../stores/useModeStore'
import { useLLMStore } from '../../stores/useLLMStore'
import { activateTab } from '../../utils/activateTab'
import { loadWorkProductCommands } from './workData'
import { CREW_PRODUCT, ProjectProductProvider, type ProjectProductConfig } from './projectProduct'
import { workProjectActivity } from './workProjectPresentation'
import { PluginOnboarding } from './PluginOnboarding'
import { importFolderChats, importFolderSetup, type FolderSetupResult, type MacSchedule } from './FolderSetup'
import { FOLDER_CHAT_IMPORTED_EVENT, type ImportedFolderChat } from './agentStartOption'
import { StartPage, type StartFolder, type StartServer } from './StartPage'
import type { WhoWorksHere } from './WhoWorksHereChip'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { prepareCrewOnboarding } from './crewOnboarding'
import type { CrewOnboarding } from './crewStarterTypes'
import { connectedWorkHistoryScope, projectMenuHistoryScope, useProjectMenuHistoryStore } from '../../stores/useProjectMenuHistoryStore'
import { notifyWorkspaceProjectsChanged, trackCreatedProjectForMenu } from '../../components/workspace/WorkspaceProjectsProvider'
import { connectedProjectKey } from '../../utils/connectedWorkPresentation'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'
import { setProductCommands } from '../../commands/registry'
import { toProductCommandDefinitions } from './productCommands'
import { cachedRemoteWorkSession, createWorkSession, deleteWorkSession, loadRemoteWorkSession, loadWorkSessionsIncludingShared, loadWorkSessionsWithOpenRemote, isWorkSessionRun, updateWorkSessionIdentity, workLLMConfigFromSelection, workLLMSelectionFromConfig, type WorkSession } from './workSessions'
import { WorkWorkspacePane, WorkWorkspaceToolbar, type WorkWorkspaceView } from './WorkWorkspacePane'
import { fileSearchShortcut, isTerminalShortcut } from './CodePaneTabs'
import { requestFileSearch } from '../../utils/fileSearchRequest'
import { OPEN_PROJECT_FILE_EVENT, findProjectFile, registerProjectFileOpener, requestOpenProjectFile, type OpenProjectFileRequest } from '../../utils/projectFileLinks'
import {
  BrainCitationProjectContext,
  OPEN_BRAIN_CITATION_EVENT,
  registerBrainCitationOpener,
  validateBrainCitationTarget,
  type OpenBrainCitationDetail,
} from '../../utils/brainCitation'
import { openWorkspaceFile } from '../../utils/openWorkspaceFile'
import { useWorkspaceStore } from '../../stores/useWorkspaceStore'
import { useCrewChatOnly, useCrewChatOnlyLine, useCrewProjectUser } from './YourComputerPanel'
import { isWorkWorkspaceViewEnabled } from './workViewGating'
import { openChatContextPanelEvent } from '../../components/workspace/ChatContextSection'
import { localFileError } from './codeLocalFiles'
import { useProductCreateRequest } from '../../hooks/useProductCreateRequest'
import { useCommandDialogStore } from '../../stores/useCommandDialogStore'
import { clampCodeSplitRatio, clampWorkSplitRatio, DEFAULT_CODE_SPLIT_RATIO, DEFAULT_TEAM_HUB_SPLIT_RATIO, isCompactSidePaneView, isFirstChatPending, isWideCodePaneView, MAX_CODE_CHAT_RATIO, MIN_CODE_CHAT_RATIO } from './workSurfaceLayoutResolver'
import { ProductWorkspaceShell } from '../../components/workspace/ProductWorkspaceShell'
import { loadAgentProfileInteractionKinds, loadAgentProfileUIPanels } from '../../utils/agentProfileCapabilities'
import { WorkProjectConfigEventWatcher } from './WorkProjectConfigEventWatcher'
import { retireWorkActivityCopies, belongsToWorkProject, findCanonicalWorkProjectTab, isWorkSideChatTab, markWorkProjectRuntimeDirty, workSideChatKey, workTabToKeepActive, type WorkRuntimeSelection } from './workTabs'
import { ChatEmptyState, startInChat, useChatShareLines } from './ChatEmptyState'
import { changeChatContext, chatSendMessageEvent } from './ChatContextItems'
import { ProjectWelcome, useProjectWelcome } from './ProjectWelcome'
import { agentsElsewhere, lastAgentsElsewhere } from './agentsElsewhere'
import { onMacRemoteControl, teamSideChats } from './teamApi'
import { keepOnlinePlaceChat } from './onlinePlaces'
import { sshConnectionUnavailableReason } from './sshChatPlaces'
import { LINKED_PROJECTS_CHANGED_EVENT } from './WorkLinkedProjectsPanel'
import { reportClientEvent } from '../../services/clientEvents'
import { TeammateFullChatBanner, useTeammateChatIdentity } from './TeammateChatIdentity'
import { TeamAgentAsk } from './TeamAgentAsk'
import { TeammateChatBackup } from './TeammateChatBackup'
import { ownerShortName } from '../../components/chat/chatTabName'
import { CrewWorksElsewhere, useCrewWorksElsewhere } from './CrewWorksElsewhere'
import { updateProductProjectDeveloperTools, updateProductProjectNativeAgentTools, updateProductProjectSelections, type ProductIdentityPatch } from '../../platform/chat/productProjects'
import type { DeveloperToolsMode } from '../../services/api-types'
import { notifyDeveloperToolsChanged } from '../../services/workspaceGit'
import { DeveloperModeContext, useDeveloperTools } from './useDeveloperTools'
import { takeSidebarProjectAction, useSidebarProjectAction } from './sidebarProjectActions'
import { type RunsOnSelection } from './RunsOnPicker'
import { rememberRunsOn } from './runsOnMemory'
import { useWorkspaceUIControl, type WorkspaceUIControlAdapter } from '../../platform/ui-control/useWorkspaceUIControl'
import { usePresentationEvents } from '../../platform/presentations/usePresentationEvents'
import { useWorkspaceViewTargetStore } from '../../stores/useWorkspaceViewTargetStore'
import { useProductSurfaceStore } from '../../stores/useProductSurfaceStore'
import { useAuthStore } from '../../stores/useAuthStore'
import { hasProductCreateAccess } from '../../utils/workflowPermissions'
import { isLocalDeployment } from '../productSurfaceConfig'
import { getActiveWorkspaceProfile, getWorkspaceScopedStorageKey, useWorkspaceConnectionStore } from '../../stores/useWorkspaceConnectionStore'
import { EntityIdentityIcon } from '../../components/ui/EntityIdentityIcon'
import DeleteProjectDialog, { type DeleteProjectInfo, type DeleteProjectPlaceKind } from './DeleteProjectDialog'
import { ProjectAgentTabs } from '../../components/chat/ProjectAgentTabs'
import { START_PROJECT_CHAT_EVENT } from './startProjectChat'

const WORK_SPLIT_PREFERENCE_KEY = 'work_workspace_split_ratio'
const WORK_VIEW_PREFERENCE_KEY = 'work_workspace_view'
const LEGACY_WORKFLOW_VIEW_KINDS = ['workflow.view'] as const
const WORK_UI_PRESENTATION_VIEWS = {
  history: 'history', context: 'context', report: 'dashboard', workflow: 'workflow', memory: 'memory', database: 'database', browser: 'browser', costs: 'costs', workshop: 'schedules', schedules: 'schedules', files: 'files',
  identity: 'identity', mcp: 'mcp', shell: 'shell',
  // ?view=share, ?view=slack and ?view=dashboards open the Access page on that section (links from the Mac app's Where
  // it lives, and dashboard links).
  share: 'mcp', slack: 'mcp', dashboards: 'mcp',
  // Legacy agent + preference ids land on the consolidated Setup views.
  llm: 'identity', email: 'mcp', folders: 'identity',
} as const satisfies Record<string, WorkWorkspaceView>
type WorkUIPresentationView = keyof typeof WORK_UI_PRESENTATION_VIEWS
const WORK_UI_LABELS: Record<WorkUIPresentationView, string> = {
  history: 'Chat history', context: 'Context', report: 'App', workflow: 'Workflow', memory: 'Memory & skills', database: 'Database', browser: 'Browser', costs: 'Costs and usage', workshop: 'Automations', schedules: 'Automations', files: 'Files',
  identity: 'Settings', mcp: 'Connections', shell: 'Terminal',
  llm: 'Agent configuration', email: 'Gmail', folders: 'Attached folders', share: 'Share', slack: 'Slack', dashboards: 'Artifacts',
}

function workPresentationView(view: WorkWorkspaceView): WorkUIPresentationView {
  return (Object.entries(WORK_UI_PRESENTATION_VIEWS).find(([, panel]) => panel === view)?.[0] ?? 'report') as WorkUIPresentationView
}

const WORKSPACE_VIEW_IDS = new Set<WorkWorkspaceView>(Object.values(WORK_UI_PRESENTATION_VIEWS))

// Someone else's Crew (owner decision 2026-10-14): a person who uses it sees the chat and, when the Crew has one,
// its dashboard. No Files, Memory, Terminal or setup: those belong to the Crew's owner. With no dashboard the
// right pane stays closed and only the chat shows.
export const SHARED_CREW_WORKSPACE_PANELS: Set<string> = new Set(['dashboard'])

// Invited Team member (crewRoleUser) on an online server project (#8602): keeps setup/files/shell/connections locked,
// while still seeing the Team right panel (context) and published dashboards when present.
export const PROJECT_USER_WORKSPACE_PANELS: Set<string> = new Set(['context', 'dashboard'])

export function normalizeWorkWorkspaceView(saved: unknown): WorkWorkspaceView | null {
  if (saved === 'history') return 'schedules'
  if (typeof saved !== 'string') return null
  if (Object.hasOwn(WORK_UI_PRESENTATION_VIEWS, saved)) return WORK_UI_PRESENTATION_VIEWS[saved as WorkUIPresentationView]
  return WORKSPACE_VIEW_IDS.has(saved as WorkWorkspaceView) ? saved as WorkWorkspaceView : null
}

function workSplitStorageKey(projectId: string): string {
  return getWorkspaceScopedStorageKey(`${WORK_SPLIT_PREFERENCE_KEY}:${projectId}`)
}

function readWorkSplitRatio(projectId?: string): number {
  if (typeof window === 'undefined' || !projectId) return 0.5
  try {
    const scopedKey = workSplitStorageKey(projectId)
    const saved = window.localStorage.getItem(scopedKey)
    if (saved !== null) {
      const value = Number.parseFloat(saved)
      return Number.isFinite(value) && value >= 0.15 && value <= 0.85 ? value : 0.5
    }
    const legacy = window.localStorage.getItem(`${WORK_SPLIT_PREFERENCE_KEY}:${projectId}`)
    if (legacy !== null) {
      const value = Number.parseFloat(legacy)
      if (Number.isFinite(value) && value >= 0.15 && value <= 0.85) {
        window.localStorage.setItem(scopedKey, legacy)
        return value
      }
    }
    return 0.5
  } catch {
    return 0.5
  }
}

function writeWorkSplitRatio(projectId: string | undefined, ratio: number) {
  if (typeof window === 'undefined' || !projectId) return
  try { window.localStorage.setItem(workSplitStorageKey(projectId), String(ratio)) } catch { /* UI preference only. */ }
}

async function restoreWorkRuntimeSelection(tabId: string, sessionId: string, workspacePath: string): Promise<WorkRuntimeSelection | null> {
  const identity = captureChatIdentity()
  const cachedRuntime = useChatStore.getState().activeSessionsCache.find(
    session => session.session_id === sessionId,
  )?.runtime
  try {
    const history = await agentApi.getChatHistoryConversation(sessionId, workspacePath, 1)
    if (!isChatIdentityCurrent(identity)) return null
    const provider = history.runtime?.provider?.trim() || cachedRuntime?.provider?.trim()
    const modelId = history.runtime?.model_id?.trim() || cachedRuntime?.model_id?.trim()
    if (!provider || !modelId) return null
    useChatStore.getState().setTabMetadata(tabId, {
      agentProfileEngine: provider,
      agentProfileModelID: modelId,
      agentProfileReasoningEffort: undefined,
    })
    return { engine: provider, provider, modelId }
  } catch {
    if (!isChatIdentityCurrent(identity)) return null
    // A new project has no history yet. A restored session can still carry the
    // authoritative native runtime in the activity cache.
    const provider = cachedRuntime?.provider?.trim()
    const modelId = cachedRuntime?.model_id?.trim()
    if (!provider || !modelId) return null
    useChatStore.getState().setTabMetadata(tabId, {
      agentProfileEngine: provider,
      agentProfileModelID: modelId,
      agentProfileReasoningEffort: undefined,
    })
    return { engine: provider, provider, modelId }
  }
}

// Crew and Code remember their selected project separately.
function selectedProjectIdFor(product: ProjectProductConfig): string | null {
  const state = useProductSurfaceStore.getState()
  return state.selectedWorkProjectId
}

// Reuse the last list when switching products; each user, workspace, and
// product has its own cache and still refreshes from the server on entry.
const workSessionLists = new Map<string, WorkSession[]>()
onChatIdentityInvalidate(() => { workSessionLists.clear() })

/** In-memory inventory only, scoped like the mounted surface; never an access grant. */
export function cachedWorkSession(projectId: string): WorkSession | undefined {
  const user = useAuthStore.getState().user?.id ?? 'local'
  const workspace = useWorkspaceConnectionStore.getState().activeWorkspaceId
  return workSessionLists.get(`work:${workspace}:${user}`)?.find(session => session.id === projectId)
}

function useWorkSessions(product: ProjectProductConfig) {
  const allowedProducts = useAuthStore(state => state.user?.allowed_products)
  const userId = useAuthStore(state => state.user?.id ?? 'local')
  const activeWorkspaceId = useWorkspaceConnectionStore(state => state.activeWorkspaceId)
  const cacheKey = `${product.profileId}:${activeWorkspaceId}:${userId}`
  const cached = useRef(workSessionLists.get(cacheKey) ?? null)
  const [sessions, setSessions] = useState<WorkSession[]>(() => cached.current ?? [])
  const selectedId = useProductSurfaceStore(state => state.selectedWorkProjectId)
  const setSelectedId = useProductSurfaceStore(state => state.setSelectedWorkProjectId)
  const [loading, setLoading] = useState(cached.current === null)
  const [error, setError] = useState<string | null>(null)
  const mutationRevision = useRef(0)

  const updateSessions = useCallback((update: WorkSession[] | ((current: WorkSession[]) => WorkSession[]), fromLoad = false) => {
    if (!fromLoad) mutationRevision.current += 1
    setSessions(current => {
      const next = typeof update === 'function' ? update(current) : update
      workSessionLists.set(cacheKey, next)
      return next
    })
  }, [cacheKey])

  const refresh = useCallback(async () => {
    const revisionAtStart = mutationRevision.current
    const selectedAtStart = selectedProjectIdFor(product)
    const listed = await loadWorkSessionsWithOpenRemote(product, selectedAtStart)
    if (mutationRevision.current !== revisionAtStart) return listed
    setError(null)
    updateSessions(listed, true)
    const current = selectedProjectIdFor(product)
    // Never overwrite a newer project switch that happened while this refresh was in flight (#7089).
    if (current !== selectedAtStart) return listed
    replaceProductSelection(() => setSelectedId(current && listed.some(item => item.product === product.profileId && item.id === current) ? current : (!current || (currentProductRoute()?.surface === product.profileId && !currentProductRoute()?.id) ? null : listed.find(item => item.product === product.profileId)?.id ?? null)))
    return listed
  }, [product, allowedProducts, setSelectedId, updateSessions])

  // A server project opened in place (#3383, #7089) is not in this window's own list: read only that project from its server.
  const [remoteLoadingId, setRemoteLoadingId] = useState<string | null>(null)
  useEffect(() => {
    if (!selectedId || !remoteProjectConnection(selectedId) || sessions.some(item => item.id === selectedId)) {
      setRemoteLoadingId(null)
      return
    }
    const cachedRemote = cachedRemoteWorkSession(selectedId)
    if (cachedRemote) {
      updateSessions(current => [...current.filter(item => item.id !== cachedRemote.id), cachedRemote], true)
      setRemoteLoadingId(null)
      return
    }
    let cancelled = false
    setRemoteLoadingId(selectedId)
    void loadRemoteWorkSession(product, selectedId).then(remote => {
      if (!cancelled && remote) updateSessions(current => [...current.filter(item => item.id !== remote.id), remote], true)
    }).catch(() => {}).finally(() => {
      if (!cancelled) setRemoteLoadingId(current => current === selectedId ? null : current)
    })
    return () => { cancelled = true }
  }, [product, selectedId, sessions, updateSessions])

  // A sidebar activity can select a Crew created outside this browser.
  useEffect(() => {
    let cancelled = false
    const revisionAtStart = mutationRevision.current
    const selectedAtStart = selectedProjectIdFor(product)
    void loadWorkSessionsWithOpenRemote(product, selectedAtStart)
      .then((listed) => {
        if (cancelled || mutationRevision.current !== revisionAtStart) return
        updateSessions(listed, true)
        const current = selectedProjectIdFor(product)
        if (current !== selectedAtStart) return
        replaceProductSelection(() => setSelectedId(current && listed.some(item => item.product === product.profileId && item.id === current) ? current : (!current || (currentProductRoute()?.surface === product.profileId && !currentProductRoute()?.id) ? null : listed.find(item => item.product === product.profileId)?.id ?? null)))
      })
      .catch((cause) => {
        if (!cancelled && mutationRevision.current === revisionAtStart) {
          setError(cause instanceof Error ? cause.message : 'Could not load projects.')
        }
      })
      .finally(() => {
        if (!cancelled) setLoading(false)
      })
    return () => { cancelled = true }
  }, [product, allowedProducts, setSelectedId, updateSessions])

  // Known projects are already in memory. Only an externally-created local selection
  // needs an extra inventory refresh; remote projects are loaded by the effect above (#7089).
  const missingSelectedId = selectedId && !remoteProjectConnection(selectedId) && !sessions.some(item => item.id === selectedId) ? selectedId : null
  useEffect(() => {
    if (loading || !missingSelectedId) return
    void refresh().catch(() => {})
  }, [loading, missingSelectedId, refresh])

  const create = useCallback(async (title: string, description: string, icon?: string, runsOn?: RunsOnSelection, rootPath?: string, firstMessage?: string, connection?: string, newFolder?: boolean, whoWorksHere?: WhoWorksHere) => {
    const session = await createWorkSession(title, description, product, runsOn, rootPath, firstMessage, connection, newFolder, whoWorksHere)
    if (runsOn?.provider) rememberRunsOn(product.profileId, runsOn.provider)
    // A folder that already has a project returns that project (one folder, one project): list it once.
    updateSessions((current) => [session, ...current.filter(item => !(item.product === session.product && item.id === session.id))])
    // Immediately update the left menu's project inventory and log create -> listed (#7242).
    const targetConnection = connection || session.connectionId
    const placeKind = !targetConnection
      ? 'local'
      : (useConnectedWorkStore.getState().connections.find(item => item.id === targetConnection)?.kind === 'ssh' ? 'ssh' : 'server')
    trackCreatedProjectForMenu(session.id, placeKind)
    console.info('[CREW_PROJECT]', {
      event: 'created',
      project: session.id,
      connection: targetConnection || 'local',
      place: placeKind,
      existing: Boolean(session.existing),
    })
    reportClientEvent('project_created', {
      project: session.id,
      detail: session.existing ? `${placeKind}_existing` : placeKind,
    })
    const historyScope = connectedWorkHistoryScope()
    const historyConnection = targetConnection || getRawActiveWorkspaceId()
    const historyKey = connectedProjectKey(historyConnection, 'crew', session.id)
    if (targetConnection) {
      useConnectedWorkStore.getState().upsertProject(targetConnection, {
        id: session.id,
        name: session.title,
        kind: 'crew',
        mode: 'builder',
        role: 'owner',
        owned_by_caller: true,
      })
    } else {
      notifyWorkspaceProjectsChanged({ op: 'upsert', project: { id: session.id, name: session.title, workspacePath: session.workspacePath } })
    }
    if (historyScope) {
      useProjectMenuHistoryStore.getState().visit(historyScope, historyKey)
      // Auto-pin newly created projects to Pinned by default so they never vanish into All projects (#7310).
      if (product.profileId === 'work' && !session.existing) {
        useProjectMenuHistoryStore.getState().setPinned(historyScope, historyKey, true, { first: true })
        console.info('[LEFT_MENU] event=new_project_auto_pinned', { project: session.id, connection: historyConnection })
      }
    }
    setSelectedId(session.id)
    // From the Projects page (/projects) the address must name the new project before New project closes, or the
    // Projects page comes back over it and its first message is lost (#6152). Same screen, no route reload, as when
    // New project is opened from inside a project.
    if (window.location.pathname === '/projects') {
      window.history.pushState({}, '', productRoutePath({ surface: product.profileId, id: session.id }))
      window.dispatchEvent(new Event('product-navigation-changed'))
    }
    return session
  }, [product, allowedProducts, setSelectedId, updateSessions])

  const remove = useCallback(async (
    projectId: string,
    origin: WorkSession['product'] = product.profileId,
    options?: { deleteFolder?: boolean },
  ) => {
    const project = sessions.find(item => item.product === origin && item.id === projectId)
    if (!project) throw new Error(`This ${product.itemNoun} is no longer available.`)
    // Shared rows fail in deleteWorkSession below; skip the session stop for
    // the reader-side stub, which has no session of its own to stop.
    // A failed stop never blocks the delete: the server itself refuses a project that is still working.
    if (!project.shared && project.sessionId) {
      await agentApi.stopSession(project.sessionId, true).catch(() => undefined)
    }
    const deleteResult = await deleteWorkSession(project, options)
    const deletedConnection = project.connectionId || remoteProjectConnection(project.id)
    if (deletedConnection) {
      useConnectedWorkStore.getState().removeProject(deletedConnection, project.id, 'crew')
    } else {
      notifyWorkspaceProjectsChanged({ op: 'remove', id: project.id })
    }

    const chatStore = useChatStore.getState()
    const projectTabs = Object.values(chatStore.chatTabs).filter(tab => tab.metadata?.agentProfileId === origin && belongsToWorkProject(tab, projectId))
    for (const tab of projectTabs) await useChatStore.getState().closeTab(tab.tabId, false)

    try {
      window.localStorage.removeItem(`${WORK_VIEW_PREFERENCE_KEY}:${projectId}`)
      window.localStorage.removeItem(`${WORK_SPLIT_PREFERENCE_KEY}:${projectId}`)
      window.localStorage.removeItem(workSplitStorageKey(projectId))
    } catch { /* UI preferences only. */ }

    writeWorkspaceViewPreference(origin, projectId, null)
    const remaining = sessions.filter(item => item.product !== origin || item.id !== projectId)
    updateSessions(remaining)
    if (origin === product.profileId && selectedProjectIdFor(product) === projectId) {
      replaceProductSelection(() => setSelectedId(remaining.find(item => item.product === product.profileId)?.id ?? null))
    }
    return deleteResult
  }, [product, sessions, setSelectedId, updateSessions])

  const updateNativeAgentTools = useCallback(async (projectId: string, enabled: boolean) => {
    const project = sessions.find(item => item.product === product.profileId && item.id === projectId)
    if (!project) throw new Error(`This ${product.itemNoun} is no longer available.`)
    if (isWorkSessionRun(project)) throw new Error(`Only the ${product.noun} owner can change this.`)
    const updated = await updateProductProjectNativeAgentTools(project, enabled, `${enabled ? 'Enable' : 'Disable'} native agent tools for ${product.noun} project ${project.title}`, 'workflow.json')
    updateSessions(current => current.map(item => item.product === updated.product && item.id === projectId ? updated : item))
    return updated
  }, [product, sessions, updateSessions])

  const updateDeveloperTools = useCallback(async (projectId: string, mode: DeveloperToolsMode) => {
    const project = sessions.find(item => item.product === product.profileId && item.id === projectId)
    if (!project) throw new Error(`This ${product.itemNoun} is no longer available.`)
    if (isWorkSessionRun(project)) throw new Error(`Only the ${product.noun} owner can change this.`)
    const updated = await updateProductProjectDeveloperTools(project, mode, `Set developer tools mode to ${mode} for ${product.noun} project ${project.title}`, 'workflow.json')
    updateSessions(current => current.map(item => item.product === updated.product && item.id === projectId ? updated : item))
    notifyDeveloperToolsChanged()
    return updated
  }, [product, sessions, updateSessions])

  const updateSelections = useCallback(async (projectId: string, patch: { selectedServers?: string[]; selectedSkills?: string[]; selectedGlobalSecrets?: string[]; workflowContextPaths?: string[] }) => {
    const project = sessions.find(item => item.product === product.profileId && item.id === projectId)
    if (!project) throw new Error(`This ${product.itemNoun} is no longer available.`)
    if (isWorkSessionRun(project)) throw new Error(`Only the ${product.noun} owner can change this.`)
    const updated = await updateProductProjectSelections(project, patch, `Update ${product.noun} project integrations ${project.title}`, 'workflow.json')
    updateSessions(current => current.map(item => item.product === updated.product && item.id === projectId ? updated : item))
    return updated
  }, [product, sessions, updateSessions])

  const updateIdentity = useCallback(async (projectId: string, patch: ProductIdentityPatch) => {
    const project = sessions.find(item => item.product === product.profileId && item.id === projectId)
    if (!project) throw new Error(`This ${product.itemNoun} is no longer available.`)
    const updated = await updateWorkSessionIdentity(project, patch)
    updateSessions(current => current.map(item => item.product === updated.product && item.id === projectId ? updated : item))
    if (patch.name?.trim()) {
      const targetConnection = updated.connectionId || remoteProjectConnection(updated.id)
      if (targetConnection) {
        useConnectedWorkStore.getState().upsertProject(targetConnection, {
          id: updated.id,
          name: updated.title,
          kind: 'crew',
          mode: 'builder',
          role: 'owner',
          owned_by_caller: true,
        })
      } else {
        notifyWorkspaceProjectsChanged({ op: 'rename', id: updated.id, name: updated.title })
      }
    }
    return updated
  }, [product, sessions, updateSessions])

  const selected = sessions.find((session) => session.product === product.profileId && session.id === selectedId)
    ?? (selectedId ? cachedRemoteWorkSession(selectedId) ?? null : null)
  const remoteLoading = Boolean(selectedId && !selected && (remoteLoadingId === selectedId || remoteProjectConnection(selectedId)))

  return {
    sessions,
    selected,
    select: setSelectedId,
    create,
    remove,
    updateNativeAgentTools,
    updateDeveloperTools,
    updateSelections,
    updateIdentity,
    refresh,
    loading,
    remoteLoading,
    error,
  }
}

// selectWorkChatTabIds picks only the ids useWorkChatTab needs from the chat
// store. It returns primitives, so with useShallow a change elsewhere in a
// tab (the chat input's saved draft) does not re-render the Work surface.
export function selectWorkChatTabIds(
  state: { chatTabs: Record<string, ChatTab>; activeTabId: string | null },
  sessionId: string | undefined,
): { canonicalTabId: string | undefined; activeProjectTabId: string | undefined } {
  if (!sessionId) return { canonicalTabId: undefined, activeProjectTabId: undefined }
  const canonical = Object.values(state.chatTabs).find(tab =>
    belongsToWorkProject(tab, sessionId) &&
    tab.metadata?.agentProfileBuilder !== true &&
    (tab.metadata?.agentProfileIsDefaultAgent === true || tab.metadata?.agentProfileConversationKey === sessionId))
  const active = state.activeTabId ? state.chatTabs[state.activeTabId] : undefined
  return {
    canonicalTabId: canonical?.tabId,
    activeProjectTabId: active && belongsToWorkProject(active, sessionId) ? active.tabId : undefined,
  }
}

export function useWorkChatTab(
  product: ProjectProductConfig,
  session: WorkSession | null,
) {
  const [failure, setFailure] = useState<{ projectId: string; message: string } | null>(null)
  const [preparedProject, setPreparedProject] = useState<string | null>(null)
  // A project just switched to has no chat tab for a moment while its tabs are made; say "Opening project…" then, not
  // "Add your first agent" (owner, 24 Nov). After two seconds an empty project is really empty.
  const [settledProject, setSettledProject] = useState<string | null>(null)
  useEffect(() => {
    const id = session?.id ?? null
    const timer = window.setTimeout(() => setSettledProject(id), 2000)
    return () => window.clearTimeout(timer)
  }, [session?.id])
  // Subscribe to the two tab ids this hook needs, never to chatTabs itself:
  // the chat input saves its draft into its tab's config, and a whole-map
  // subscription re-rendered the Work surface (and the workspace pane beside
  // the chat) on every keystroke.
  const sessionId = session?.id
  const globalPageOpen = useAppStore(state => state.adminPage !== null || state.showSchedulesOverview)
  const showProviders = useLLMStore(state => state.showLLMModal)
  const tabIdsCacheRef = useRef<{
    chatTabs: Record<string, ChatTab> | null
    activeTabId: string | null
    sessionId: string | undefined
    result: { canonicalTabId: string | undefined; activeProjectTabId: string | undefined }
  }>({ chatTabs: null, activeTabId: null, sessionId: undefined, result: { canonicalTabId: undefined, activeProjectTabId: undefined } })
  const { canonicalTabId, activeProjectTabId } = useChatStore(useShallow(state => {
    const cached = tabIdsCacheRef.current
    if (cached.chatTabs === state.chatTabs && cached.activeTabId === state.activeTabId && cached.sessionId === sessionId) {
      return cached.result
    }
    const result = selectWorkChatTabIds(state, sessionId)
    tabIdsCacheRef.current = { chatTabs: state.chatTabs, activeTabId: state.activeTabId, sessionId, result }
    return result
  }))
  // The route boundary keeps this admitted project mounted while the next link is checked.
  // Retain its displayed chat, not its Main fallback, if global selection moves ahead of the surface.
  const displayedChat = useRef<{ projectId: string; tabId: string } | null>(null)
  useLayoutEffect(() => {
    if (sessionId && activeProjectTabId) displayedChat.current = { projectId: sessionId, tabId: activeProjectTabId }
  }, [sessionId, activeProjectTabId])
  const sessionRef = useRef(session)
  sessionRef.current = session
  const projectId = session?.id
  useWorkChatModels(product.profileId, projectId, session?.llmConfig)
  const [routeRevision, setRouteRevision] = useState(0)
  useEffect(() => {
    const onRoute = () => setRouteRevision(value => value + 1)
    window.addEventListener('popstate', onRoute)
    return () => window.removeEventListener('popstate', onRoute)
  }, [])


  useEffect(() => {
    const target = sessionRef.current
    if (!target || target.id !== projectId) return
    let cancelled = false
    const prepare = async () => {
      try {
        useModeStore.getState().setModeCategory('multi-agent')
        useAppStore.getState().setAgentMode('multi-agent')
        await waitForChatStoreHydration()
        if (cancelled) return

        // Opening a project is not permission to create an agent. Only resolve
        // an existing Main; other agents are projected by WorkChatTabs below.
        const agents = await listProjectSideChats(product.profileId, target.id, true)
        if (cancelled) return
        setPreparedProject(target.id)
        if (!agents.some(agent => agent.is_default_agent)) {
          const state = useChatStore.getState()
          // The server's list is what this person may open here. A chat kept from an earlier visit that it no
          // longer lists (a project's User once saw the owner's chats) is closed, not left open and refused.
          const listed = new Set(agents.map(agent => agent.session_id).filter(Boolean))
          for (const tab of Object.values(state.chatTabs)) {
            if (!belongsToWorkProject(tab, target.id)) continue
            // Teammates' agents and the person's online agents come from their own lists (teamSideChats,
            // onlineAgentSideChats), never this one; closing them here re-opened them on every project open.
            const otherList = tab.metadata?.agentProfileConversationKey?.startsWith(`${target.id}:team:`) || !!tab.metadata?.agentProfileOnlineProject
            if (tab.sessionId && !otherList && !listed.has(tab.sessionId) && tab.metadata?.agentProfileTabCanWrite !== true) {
              void state.closeTab(tab.tabId, false)
              continue
            }
            if (tab.metadata?.agentProfileIsDefaultAgent) {
              state.setTabMetadata(tab.tabId, { agentProfileIsDefaultAgent: false })
            }
          }
          setFailure(current => current?.projectId === target.id ? null : current)
          return
        }
        const chatStore = useChatStore.getState()
        // The route boundary still checks project access. A prepared local Main does not need
        // resolving/recreating whenever the person returns to an already-open project.
        const prepared = Object.values(chatStore.chatTabs).find(tab => tab.metadata?.agentProfileId === product.profileId &&
          tab.metadata?.agentProfileProjectId === target.id && tab.metadata?.agentProfileConversationKey === target.id &&
          tab.metadata?.agentProfileIsDefaultAgent && tab.metadata?.agentProfileMCPSelectionInitialized && tab.sessionId)
        const defaultAgentRow = agents.find(agent => agent.is_default_agent || agent.conversation_key === target.id)
        if (prepared) {
          if (defaultAgentRow?.name && prepared.name !== defaultAgentRow.name) chatStore.renameTab(prepared.tabId, defaultAgentRow.name)
          setFailure(current => current?.projectId === target.id ? null : current)
          return
        }
        const savedRuntime = workLLMSelectionFromConfig(target.llmConfig)
        const savedServers = target.selectedServers.length > 0 ? target.selectedServers : ['NO_SERVERS']
        const savedSkills = target.selectedSkills
        const requested = workOpeningAgentKey(product.profileId, target.id, currentProductRoute())
        const conversation = await agentApi.resolveAgentProfileConversation(product.profileId, {
          conversation_key: target.id,
          requested_agent: requested,
        })
        if (cancelled) return

        if (conversation.choose_agent) return

        const previousActiveWasMain = Boolean(chatStore.activeTabId && chatStore.chatTabs[chatStore.activeTabId]?.metadata?.agentProfileIsDefaultAgent && belongsToWorkProject(chatStore.chatTabs[chatStore.activeTabId], target.id))
        for (const tab of Object.values(chatStore.chatTabs)) {
          if (belongsToWorkProject(tab, target.id) && tab.sessionId !== conversation.session_id && tab.metadata?.agentProfileIsDefaultAgent) chatStore.setTabMetadata(tab.tabId, { agentProfileIsDefaultAgent: false })
        }
        const projectMetadata = {
          mode: 'multi-agent',
          agentProfileId: product.profileId,
          agentProfileVersion: product.profileVersion,
          agentProfileWorkspace: target.workspacePath,
          agentProfileFilesPath: target.filesPath,
          agentProfileProjectId: target.id,
          agentProfileProjectTitle: target.title,
          agentProfileChatContract: 'profile-v1',
          agentProfileBuilder: false,
          agentProfileIsDefaultAgent: conversation.is_default_agent === true,
          agentProfileTabOwnerID: conversation.tab_owner_id,
          agentProfileTabOwnerName: conversation.tab_owner_name,
          agentProfileTabCanWrite: conversation.can_write,
          agentProfileConversationKey: conversation.conversation_key,
          agentProfileConversationId: conversation.conversation_id,
          agentProfileChatLocation: conversation.chat_location === 'mac' ? 'mac' : undefined,
          agentProfileChatProvider: conversation.provider,
          agentProfileChatConnectionID: conversation.connection_id,
          ...(conversation.chat_location === 'mac' ? {
            agentProfileEngine: conversation.provider,
            agentProfileModelID: conversation.model_id,
            agentProfileReasoningEffort: conversation.reasoning_effort,
            agentProfileConnectionID: undefined,
            agentProfileChatModelLabel: conversation.model_id || 'On your Mac',
            agentProfileCanOpenModels: false,
          } : savedRuntime ? {
            agentProfileEngine: savedRuntime.provider,
            agentProfileConnectionID: savedRuntime.connectionId,
            agentProfileModelID: savedRuntime.modelId,
            agentProfileReasoningEffort: savedRuntime.reasoningEffort,
          } : {}),
        } as const

        // Reuse the local projection of the server-owned canonical session when
        // one exists, including the old blank Builder after migration.
        const matching = findCanonicalWorkProjectTab(chatStore.chatTabs, target.id, conversation.session_id)
        if (matching) chatStore.setTabMetadata(matching.tabId, projectMetadata)

        const previousActiveTabId = useChatStore.getState().activeTabId
        const listedMain = agents.find(agent => agent.conversation_key === conversation.conversation_key || agent.is_default_agent)
        const canonicalTabId = await chatStore.createChatTab(listedMain?.name || 'Chat', projectMetadata, conversation.session_id, { activate: false })
        if (cancelled) return
        if (listedMain?.name) chatStore.renameTab(canonicalTabId, listedMain.name)
        // Resolve Main without activating it over a side chat the person picked (PLAT-571), and use switchTab
        // rather than activateTab so background hydration never dismisses Settings/AI accounts (#5635).
        const keepActive = !previousActiveWasMain && workTabToKeepActive(useChatStore.getState().chatTabs, previousActiveTabId, target.id, canonicalTabId)
        if (keepActive) chatStore.switchTab(keepActive)
        chatStore.setTabMetadata(canonicalTabId, { ...projectMetadata, agentProfileMCPSelectionInitialized: true })
        chatStore.setTabConfig(canonicalTabId, { selectedServers: savedServers, selectedSkills: savedSkills })

        retireWorkActivityCopies(canonicalTabId)

        // ChatArea owns loading the selected conversation, including the main tab.
        if (!savedRuntime) {
          await restoreWorkRuntimeSelection(canonicalTabId, conversation.session_id, target.workspacePath)
        }
        if (cancelled) return
        setFailure(current => current?.projectId === target.id ? null : current)
      } catch (cause) {
        const detail = (cause as { response?: { data?: { error?: string | { message?: string } } } })?.response?.data?.error
        const message = typeof detail === 'string' ? detail : detail?.message
        if (!cancelled) setFailure({ projectId: target.id, message: message || (cause instanceof Error ? cause.message : `Could not open ${product.noun}.`) })
      }
    }
    void prepare()
    return () => { cancelled = true }
  }, [product, projectId])

  // Manifest changes (identity, model, MCPs, or skills) update the existing
  // local tab in place. They must not restart the expensive conversation
  // resolution and history hydration performed above.
  useEffect(() => {
    if (!session) return
    // The primary chat and every side chat of the project share its identity,
    // MCPs and skills (PLAT-571).
    const projectTabs = Object.values(useChatStore.getState().chatTabs).filter(candidate =>
      belongsToWorkProject(candidate, session.id) &&
      candidate.metadata?.agentProfileBuilder !== true &&
      (candidate.metadata?.agentProfileIsDefaultAgent || candidate.metadata?.agentProfileConversationKey === session.id || isWorkSideChatTab(candidate, session.id)))
    for (const tab of projectTabs) {
    if (tab.metadata?.agentProfileConversationKey?.startsWith(`${session.id}:chat:agent-`)) continue
    // Each chat's model comes from the server's per-chat rows (applyWorkChatModels).
    // Copying the Crew's model here put a Codex engine under a Claude label (PLAT-872-75).
    const metadata = {
      agentProfileWorkspace: session.workspacePath,
      agentProfileFilesPath: session.filesPath,
      agentProfileProjectTitle: session.title,
    }
    if (Object.entries(metadata).some(([key, value]) => tab.metadata?.[key as keyof typeof tab.metadata] !== value)) {
      useChatStore.getState().setTabMetadata(tab.tabId, metadata)
    }
    const selectedServers = session.selectedServers.length > 0 ? session.selectedServers : ['NO_SERVERS']
    const selectedSkills = session.selectedSkills
    const sameList = (left: string[] | undefined, right: string[]) =>
      left?.length === right.length && left.every((value, index) => value === right[index])
    if (!sameList(tab.config.selectedServers, selectedServers) || !sameList(tab.config.selectedSkills, selectedSkills)) {
      useChatStore.getState().setTabConfig(tab.tabId, { selectedServers, selectedSkills })
    }
    }
  }, [session])

  useLayoutEffect(() => {
    // Resolving a chat after navigating here must not dismiss the requested
    // Users, Providers or Schedules page. Activate it when returning to work.
    const route = currentProductRoute()
    // A pending cross-project link belongs to the destination. The old mounted surface must not
    // overwrite its selected agent with this project's Main while admission is still in flight.
    if (route?.surface === product.profileId && route.id && route.id !== projectId) return
    const requestedAgent = route?.surface === product.profileId && route.id === projectId ? route.agent : undefined
    if (requestedAgent && projectId) {
      const key = workConversationKey(projectId, requestedAgent)
      const state = useChatStore.getState()
      const existing = Object.values(state.chatTabs).find(tab => belongsToWorkProject(tab, projectId || '') && tab.metadata?.agentProfileConversationKey === key && !tab.metadata?.isViewOnly)
      if (existing && state.activeTabId !== existing.tabId) activateTab(existing.tabId)
      if (requestedAgent !== 'main') return
    }
    if (canonicalTabId && !activeProjectTabId && !globalPageOpen && !showProviders) activateTab(canonicalTabId)
  }, [activeProjectTabId, canonicalTabId, globalPageOpen, showProviders, product.profileId, projectId, routeRevision])
  const destination = currentProductRoute()
  const departing = destination?.surface === product.profileId && !!destination.id && destination.id !== projectId
  const displayed = displayedChat.current
  const retainedTabId = displayed && displayed.projectId === projectId ? displayed.tabId : undefined
  const retainedTab = retainedTabId ? useChatStore.getState().chatTabs[retainedTabId] : undefined
  const previousProjectTabId = retainedTab && belongsToWorkProject(retainedTab, projectId || '') ? retainedTabId : null
  const requestedAgent = destination?.surface === product.profileId && destination.id === projectId ? destination.agent : undefined
  const activeConversation = activeProjectTabId ? useChatStore.getState().chatTabs[activeProjectTabId]?.metadata?.agentProfileConversationKey : undefined
  const awaitingRequestedAgent = !!projectId && !!requestedAgent && requestedAgent !== 'main' && activeConversation !== workConversationKey(projectId, requestedAgent)
  return {
    // Do not flash Main while the specifically requested agent is being restored.
    // Switching projects shows "Opening project…", never the previous project's chat (owner, 24 Nov: a server project
    // takes 1-3 s to answer, and the old chat looked like the new one).
    tabId: departing ? null : awaitingRequestedAgent ? null : activeProjectTabId ?? canonicalTabId ?? null,
    canonicalTabId: canonicalTabId ?? null,
    projectReady: preparedProject === projectId && !departing && settledProject === projectId,
    error: failure && failure.projectId === session?.id ? failure.message : null,
  }
}

const MAX_WORK_AGENT_CACHE = 64
const workAgentLists = new Map<string, { listed: AgentProfileSideChat[] }>()
// Each project's last read of teammates' agents (a second read, through the online copy). A failed read or the
// route's first list (without them) keeps these, so their rows do not drop out of their groups and come back on
// the next read (owner, 20 Nov).
const lastTeammateAgents = new Map<string, AgentProfileSideChat[]>()
let workAgentCachesIdentity = captureChatIdentity()

function ensureCurrentWorkAgentCaches(): void {
  const identity = captureChatIdentity()
  if (identity !== workAgentCachesIdentity) {
    workAgentCachesIdentity = identity
    workAgentLists.clear()
    lastTeammateAgents.clear()
  }
}

function workAgentScopeKey(profileId: string, projectId: string): string {
  const user = useAuthStore.getState().user?.id ?? 'local'
  const workspace = useWorkspaceConnectionStore.getState().activeWorkspaceId
  return JSON.stringify([workspace, user, profileId, projectId])
}

function setBoundedMap<V>(map: Map<string, V>, key: string, value: V): void {
  if (map.has(key)) map.delete(key)
  else if (map.size >= MAX_WORK_AGENT_CACHE) {
    const oldest = map.keys().next().value
    if (oldest !== undefined) map.delete(oldest)
  }
  map.set(key, value)
}

/** Seed the list from the route's fresh server check before mounting the next project. */
export function rememberWorkAgentList(projectId: string, rows: AgentProfileSideChat[]) {
  ensureCurrentWorkAgentCaches()
  const key = workAgentScopeKey('work', projectId)
  // Main is one of the server's agent rows, listed like every other (PLAT-746-885).
  setBoundedMap(workAgentLists, key, { listed: [...rows, ...(lastTeammateAgents.get(key) ?? []), ...lastAgentsElsewhere('work', projectId)] })
}

// Shared project setup is independent of any agent's browser tab.
function workProjectChatSeed(session: WorkSession, profileId: string) {
  const runtime = workLLMSelectionFromConfig(session.llmConfig)
  return {
    metadata: {
      mode: 'multi-agent' as const,
      agentProfileId: profileId,
      agentProfileWorkspace: session.workspacePath,
      agentProfileFilesPath: session.filesPath,
      agentProfileProjectId: session.id,
      agentProfileProjectTitle: session.title,
      agentProfileChatContract: 'profile-v1' as const,
      agentProfileBuilder: false,
      ...(runtime ? { agentProfileEngine: runtime.provider, agentProfileConnectionID: runtime.connectionId,
        agentProfileModelID: runtime.modelId, agentProfileReasoningEffort: runtime.reasoningEffort } : {}),
    },
    config: { selectedServers: session.selectedServers.length ? session.selectedServers : ['NO_SERVERS'], selectedSkills: session.selectedSkills },
  }
}

export function WorkChatTabs({ projectId, projectName, canonicalTabId, profileId, allowSideChats, onOpenIdentity, projectSession, request, onRequestHandled, hideAddAgent = false, projectActionReady = true, onImportAvailabilityChange, nativeHeader }: {
  projectSession: WorkSession
  /** A native chat shown in the chat area: its header, and whether it is the person's own (#6242). */
  nativeHeader?: { node: React.ReactNode; own: boolean }
  /** An action asked for from the project's start page; handled once, by this project's tabs only. */
  request?: ProjectStartRequest | null
  onRequestHandled?: () => void
  hideAddAgent?: boolean
  projectActionReady?: boolean
  onImportAvailabilityChange?: (availability: { projectId: string; chats: boolean; otherChats?: boolean; mcp: boolean; folder?: string } | null) => void
  projectId: string
  projectName: string
  canonicalTabId: string
  profileId: string
  allowSideChats: boolean
  onOpenIdentity?: () => void
}) {
  const includeProjectTab = useCallback(
    (tab: ChatTab, id: string) => id === canonicalTabId || belongsToWorkProject(tab, projectId),
    [canonicalTabId, projectId],
  )
  const chatTabs = useFilteredChatTabsWithoutDrafts(includeProjectTab, { ignoreLastAccessedAt: true })
  const activeTabId = useChatStore(state => state.activeTabId)
  const projectSeed = workProjectChatSeed(projectSession, profileId)
  const [importLocalChat, setImportLocalChat] = useState(false)
  // Import a chat for a chat on a machine (#6764): the project there, and whether its folder has no chats of its own.
  const [discoverSkills, setDiscoverSkills] = useState(false)
  const mine = request?.projectId === projectId && (!request.destination || (
    projectActionReady && request.destination === (projectSession.connectionId || getRawActiveWorkspaceId())
  )) ? request.kind : undefined
  useEffect(() => {
    if (mine === 'importChat') { onRequestHandled?.(); setImportLocalChat(true) }
    if (mine === 'skills') { onRequestHandled?.(); if (allowSideChats) setDiscoverSkills(true) }
  }, [mine, allowSideChats, onRequestHandled])
  const [localImportProject, setLocalImportProject] = useState<string | null>(null)
  const [mcpImportProject, setMcpImportProject] = useState('')
  // A project in a folder AgentWorks made has no chats of its own, but can bring one in from another folder (#6267).
  const [otherChatsProject, setOtherChatsProject] = useState('')
  const [projectFolder, setProjectFolder] = useState('')
  const projectConnId = remoteProjectConnection(projectId)
  const projectSSHConnection = useConnectedWorkStore(state =>
    projectConnId ? state.connections.find(item => item.id === projectConnId && item.kind === 'ssh') : undefined,
  )
  const sshImportConnection = projectSSHConnection?.id
  useEffect(() => {
    const abort = new AbortController()
    setMcpImportProject('')
    if (allowSideChats && profileId === 'work') {
      setLocalImportProject(null)
      void api.get('/api/agent-profiles/work/local-project', { params: { project_id: projectId, availability: true }, connection: sshImportConnection, signal: abort.signal })
        .then(({ data }) => { if (!abort.signal.aborted) { setLocalImportProject(data.can_import_local_chats ? projectId : ''); setMcpImportProject(data.can_import_mcp ? projectId : ''); setOtherChatsProject(data.can_import_other_chats ? projectId : ''); setProjectFolder(typeof data.folder === 'string' ? data.folder : '') } })
        .catch(() => { if (!abort.signal.aborted) setLocalImportProject('') })
    } else setLocalImportProject('')
    return () => abort.abort()
  }, [allowSideChats, profileId, projectId, sshImportConnection])
  useEffect(() => {
    onImportAvailabilityChange?.({ projectId, chats: localImportProject === projectId, otherChats: otherChatsProject === projectId, mcp: mcpImportProject === projectId, folder: projectFolder || undefined })
    return () => onImportAvailabilityChange?.(null)
  }, [localImportProject, otherChatsProject, mcpImportProject, projectFolder, projectId, onImportAvailabilityChange])
  const [opening, setOpening] = useState(false)
  const canonicalSessionId = chatTabs[canonicalTabId]?.sessionId
  // Which agents this project has, their names, order and pins come from the server's list (the person's
  // product-conversations record, also changed over MCP). A browser tab is only the open window of a listed chat: a tab
  // the server does not list is not shown, whatever this browser remembered about it. null = not loaded yet.
  const userId = useAuthStore(state => state.user?.id ?? 'local')
  const workspaceId = useWorkspaceConnectionStore(state => state.activeWorkspaceId)
  const listCacheKey = JSON.stringify([workspaceId, userId, profileId, projectId])
  const tabScope = sidebarTabScope(projectSession.connectionId || remoteProjectConnection(projectId) || workspaceId, userId, profileId, projectId)
  // A warm list can precede its tabs. Only keys from the last completed
  // reconciliation can be classified as closed while this project is inactive.
  const [restoredList, setRestoredList] = useState<string | null>(null)
  const [listed, setListed] = useState<AgentProfileSideChat[] | null>(() => {
    ensureCurrentWorkAgentCaches()
    const first = workAgentLists.get(listCacheKey)?.listed
    if (first) return first
    const rows = peekProjectSideChats(profileId, projectId, true)
    return rows && [...rows, ...lastAgentsElsewhere(profileId, projectId)]
  })
  // Reuse only this account/connection/project's last server list while refreshing.
  useEffect(() => {
    ensureCurrentWorkAgentCaches()
    if (listed) setBoundedMap(workAgentLists, listCacheKey, { listed })
  }, [listCacheKey, listed])
  const { sideChats, tabs, visibleSessionKey } = useMemo(() => {
    const allTabs = Object.values(chatTabs)
    const nextSideChats = (listed || [])
      .map(chat => allTabs.find(tab => tab.tabId !== canonicalTabId && matchesWorkConversation(tab, profileId, projectId, chat.conversation_key)))
      .filter((tab): tab is ChatTab => !!tab)
    const nextTabs = [
      ...(chatTabs[canonicalTabId] ? [chatTabs[canonicalTabId]] : []),
      ...nextSideChats,
      // Run and activity views this browser opened are not agents; they stay until closed.
      ...allTabs.filter(tab => belongsToWorkProject(tab, projectId) && tab.metadata?.isViewOnly === true && tab.sessionId !== canonicalSessionId && !listed?.some(chat => chat.session_id === tab.sessionId)),
    ]
    const nextVisibleSessionKey = nextTabs
      .map(tab => tab.sessionId)
      .filter((sid): sid is string => Boolean(sid))
      .sort()
      .join(',')
    return { sideChats: nextSideChats, tabs: nextTabs, visibleSessionKey: nextVisibleSessionKey }
  }, [chatTabs, listed, canonicalTabId, profileId, projectId, canonicalSessionId])
  // Agents running elsewhere are listed by their own place, not by this project's server.
  const listedElsewhere = (listed || []).filter(chat => chat.online_project)
  const applyServerOrder = (rows: AgentProfileSideChat[]) => {
    const listed = [...rows, ...listedElsewhere.filter(chat => !rows.some(row => row.conversation_key === chat.conversation_key))]
    setListed(listed)
    const state = useChatStore.getState()
    for (const chat of listed) {
      const tab = Object.values(state.chatTabs).find(item => item.metadata?.agentProfileConversationKey === chat.conversation_key)
      if (tab && ((tab.metadata?.agentProfileTabPosition || 0) !== (chat.position || 0) || (tab.metadata?.agentProfileTabPinned !== false) !== (chat.pinned !== false))) state.setTabMetadata(tab.tabId, { agentProfileTabPosition: chat.position || 0, agentProfileTabPinned: chat.pinned !== false })
    }
  }
  useEffect(() => {
    const onFork = (event: Event) => {
      const detail = (event as CustomEvent<{ projectId: string; chat: AgentProfileSideChat }>).detail
      if (detail?.projectId !== projectId) return
      setListed(current => [...(current || []).filter(row => row.conversation_key !== detail.chat.conversation_key), detail.chat])
      void syncRef.current()
    }
    window.addEventListener(chatForkedEvent, onFork)
    return () => window.removeEventListener(chatForkedEvent, onFork)
  }, [projectId])
  // Memoize workProjectActivity on (activeSessionsCache, visibleSessionKey, projectId)
  // so SSE/streaming updates to unrelated store slices never re-scan sessions (#7609).
  const projectActivityCacheRef = useRef<{
    sessions: ActiveSessionInfo[] | null
    visibleSessionKey: string
    projectId: string
    result: 'running' | 'waiting' | null
  }>({ sessions: null, visibleSessionKey: '', projectId: '', result: null })
  const projectActivity = useChatStore(state => {
    const cached = projectActivityCacheRef.current
    if (
      cached.sessions === state.activeSessionsCache &&
      cached.visibleSessionKey === visibleSessionKey &&
      cached.projectId === projectId
    ) {
      return cached.result
    }
    const result = workProjectActivity(state.activeSessionsCache, tabs, projectId)
    projectActivityCacheRef.current = {
      sessions: state.activeSessionsCache,
      visibleSessionKey,
      projectId,
      result,
    }
    return result
  })
  const selectTab = (nextTabId: string) => { openAgentTab(nextTabId) }
  const closeProjectTab = (closingTabId: string) => {
    void closeWorkspaceChatTab(closingTabId, canonicalTabId).catch(() => {
      useChatStore.getState().addToast('Could not stop this agent. Try closing it again.', 'error')
    }).finally(() => { void syncRef.current() })
  }
  const discardEmptyProjectTab = (closingTabId: string) => {
    void closeWorkspaceChatTab(closingTabId, canonicalTabId, { silentIfEmpty: true }).catch(() => {
      useChatStore.getState().addToast('Could not stop this agent. Try closing it again.', 'error')
    }).finally(() => { void syncRef.current() })
  }
  const renameSideChat = async (tab: ChatTab, name: string) => {
    const title = name.trim()
    if (!title || !tab.sessionId) return false
    const previousTabName = tab.name
    const key = tab.metadata?.agentProfileConversationKey
    const matchesRow = (row: AgentProfileSideChat) =>
      row.session_id === tab.sessionId || (Boolean(key) && row.conversation_key === key)
    let previousListed: AgentProfileSideChat[] | null = null
    // Optimistically update both the tab and the server-listed row so the header and sidebar reflect the rename immediately.
    useChatStore.getState().renameTab(tab.tabId, title)
    setListed(current => {
      previousListed = current
      return current ? current.map(row => (matchesRow(row) ? { ...row, name: title } : row)) : current
    })
    try {
      // A chat elsewhere is saved in its own project there, not in this project's workspace (#6764).
      const place = tab.metadata?.agentProfileOnlineProject
      const elsewhere = !place ? undefined : place.connection
        ? await loadRemoteWorkSession(CREW_PRODUCT, place.id).catch(() => undefined)
        : (await loadWorkSessionsIncludingShared(CREW_PRODUCT).catch(() => [])).find(item => item.id === place.id)
      await agentApi.renameChatHistorySession(tab.sessionId, title, place ? elsewhere?.workspacePath : tab.metadata?.agentProfileWorkspace)
      clearSideChatListCache()
      void syncRef.current()
      return true
    } catch {
      useChatStore.getState().renameTab(tab.tabId, previousTabName)
      if (previousListed !== null) setListed(previousListed)
      useChatStore.getState().addToast('Could not rename this agent. Try again.', 'error')
      return false
    }
  }
  // A side chat is a second full Builder chat in the same project: same
  // folder, model, MCPs and skills as the primary, its own conversation.
  // No name: a new chat the server names from its first message (#4439); the tab says "New chat" until then.
  const namingUntil = useRef(0)
  const startedRequest = useRef(new WeakSet<ProjectStartRequest>())
  const openSideChat = async (requestedName: string) => {
    const fresh = mine === 'start' ? request?.firstMessage : undefined
    const identity = captureChatIdentity()
    const typed = requestedName.trim()
    const name = typed || 'New chat'
    if (opening) return false
    if (fresh && request) {
      if (startedRequest.current.has(request)) return false
      startedRequest.current.add(request)
      if (request.destination !== (remoteProjectConnection(projectId) || getRawActiveWorkspaceId())) {
        useChatStore.getState().addToast('Project location changed. Choose the project again.', 'error')
        return false
      }
    }
    const primary = projectSeed
    setOpening(true)
    try {
      const id = randomUUID().slice(0, 8)
      const key = workSideChatKey(projectId, id)
      // The server names the new tab's agent and its chat title from this name, and starts it on the model of the chat
      // it is opened from (the active one); its chat-models answer then shows that model.
      const opener = activeTabId ? chatTabs[activeTabId] : undefined
      const openedFrom = !fresh && opener && belongsToWorkProject(opener, projectId) ? opener.metadata?.agentProfileConversationKey : undefined
      if (!typed) namingUntil.current = Date.now() + 120_000
      // Omit the old reuse trigger so even older machines create the requested key (#7489).
      const conversation = await agentApi.resolveAgentProfileConversation(profileId, { conversation_key: key, ...(typed ? { name: typed } : fresh ? { trigger: 'new_target' } : {}), ...(openedFrom ? { opened_from: openedFrom } : {}) })
      if (!isChatIdentityCurrent(identity)) return false
      if (conversation.conversation_key !== key || !conversation.session_id || conversation.can_write === false) {
        throw new Error('Could not start a new thread in this project.')
      }
      // The model picked on New: the new chat starts on it, before its first message.
      const picked = fresh ? request?.runsOn : undefined
      if (picked) await agentApi.setAgentProfileChatModel(profileId, projectId, { conversation_key: key, engine: picked.provider, model_id: picked.modelId, reasoning_effort: picked.reasoningEffort, connection_id: picked.connectionId }, remoteProjectConnection(projectId))
      const createdChat = { conversation_key: key, conversation_id: conversation.conversation_id, session_id: conversation.session_id, name, can_write: true, pinned: true }
      if (profileId === 'work') publishProjectChatCreated({
        identity, projectId, connectionId: projectSession.connectionId || remoteProjectConnection(projectId) || getRawActiveWorkspaceId(), chat: createdChat,
      })
      // A concurrent list refresh may already have opened this exact new key.
      const reused = Object.values(useChatStore.getState().chatTabs).find(tab => tab.metadata?.agentProfileConversationKey === conversation.conversation_key)
      if (reused) {
        openAgentTab(reused.tabId)
        activateTab(reused.tabId)
        if (fresh) {
          if (reused.sessionId !== conversation.session_id) throw new Error('The thread changed. Your message was not sent.')
          await sendWorkspacePaneMessageToChat({ tabId: reused.tabId, message: fresh })
        }
        return
      }
      // The server now holds this chat; show its row at once rather than after the next list.
      setListed(current => [...(current || []).filter(chat => chat.conversation_key !== key), createdChat])
      const chatStore = useChatStore.getState()
      const tabId = await chatStore.createChatTab(name, {
        ...primary.metadata,
        agentProfileChatLocation: conversation.chat_location,
        agentProfileIsDefaultAgent: false,
        agentProfileBuilder: false,
        agentProfileChatModelOverride: Boolean(openedFrom),
        ...(openedFrom && opener?.metadata ? { agentProfileChatModelLabel: opener.metadata.agentProfileChatModelLabel, agentProfileEngine: opener.metadata.agentProfileEngine, agentProfileModelID: opener.metadata.agentProfileModelID, agentProfileReasoningEffort: opener.metadata.agentProfileReasoningEffort } : {}),
        agentProfileTabOwnerID: conversation.tab_owner_id,
        agentProfileTabOwnerName: conversation.tab_owner_name,
        agentProfileTabCanWrite: conversation.can_write,
        agentProfileTabPinned: true,
        agentProfileConversationKey: conversation.conversation_key,
        agentProfileConversationId: conversation.conversation_id,
        agentProfileMCPSelectionInitialized: true,
      }, conversation.session_id)
      chatStore.renameTab(tabId, name)
      openAgentTab(tabId)
      chatStore.setTabConfig(tabId, {
        selectedServers: primary.config.selectedServers,
        selectedSkills: primary.config.selectedSkills,
      })
      activateTab(tabId)
      // Address the resolved tab, never the previously active conversation.
      if (fresh && isChatIdentityCurrent(identity)) await sendWorkspacePaneMessageToChat({ tabId, message: fresh })
    } catch (cause) {
      useChatStore.getState().addToast(cause instanceof Error ? cause.message : 'Could not open a new agent.', 'error')
      return false
    } finally {
      setOpening(false)
    }
    openingRef.current = false
    void syncRef.current()
  }
  // A tab another chat opened (open_project_chat, the code tool) is known to the server only: open the ones this browser
  // does not show yet, on load and while the project is on screen. The active tab stays the one the person is in.
  const openingRef = useRef(false)
  openingRef.current = opening
  const syncRef = useRef<() => Promise<void>>(async () => {})
  useEffect(() => {
    if (!allowSideChats) return
    let cancelled = false
    let busy = false
    let refreshRequested = false
    const sync = async (force = false) => {
      if (busy) { refreshRequested = true; return }
      if (openingRef.current || document.visibilityState === 'hidden') return
      busy = true
      // Only a list read after the request can have the chat it asks for: one already being read opened nothing (#6795).
      const wantedAgent = queuedTeammateAgent(projectId)
      const identity = captureChatIdentity()
      try {
        // In the Mac app the Team members' own agents are listed from the Crew's online copy, as real tabs like on the
        // website (they are read from the server; only their owner types).
        // The person's own agents online or on a machine are real tabs here too, running there (#4121, #6730).
        const [rows, teammates, elsewhere] = await Promise.all([
          listProjectSideChats(profileId, projectId, true, force),
          teamSideChats(profileId, projectId).catch(() => undefined),
          agentsElsewhere(profileId, projectId),
        ])
        if (cancelled || !isChatIdentityCurrent(identity)) return
        ensureCurrentWorkAgentCaches()
        const scopeKey = workAgentScopeKey(profileId, projectId)
        if (teammates) setBoundedMap(lastTeammateAgents, scopeKey, teammates)
        const remoteConn = remoteProjectConnection(projectId)
        if (remoteConn) {
          for (const chat of rows) if (chat.session_id) registerRemoteSession(chat.session_id, remoteConn)
        }
        rows.push(
          ...(teammates ?? lastTeammateAgents.get(scopeKey) ?? []),
          ...elsewhere,
        )
        if (cancelled || !isChatIdentityCurrent(identity)) return
        // Main is one of the server's agent rows, listed like every other (PLAT-746-885): a browser tab whose
        // main-chat mark was lost no longer hides it.
        const listed = rows
        // Online chats the website's own list names are on this same server: no other connection (#6758).
        for (const chat of listed) if (chat.online_project && !chat.online_project.connection) chat.online_project = { ...chat.online_project, connection: '' }
        for (const chat of listed) {
          const state = useChatStore.getState()
          const primary = workProjectChatSeed(projectSession, profileId)
          if (cancelled || openingRef.current) return
          const tabs = Object.values(state.chatTabs)
          const existing = tabs.find(tab => matchesWorkConversation(tab, profileId, projectId, chat.conversation_key))
          if (existing) {
            if (chat.session_id && existing.sessionId !== chat.session_id && !existing.isStreaming) {
              state.updateTabSessionId(existing.tabId, chat.session_id)
            }
            const location = chat.chat_location === 'mac' ? 'mac' : undefined
            if (existing.metadata?.agentProfileChatLocation !== location) state.setTabMetadata(existing.tabId, { agentProfileChatLocation: location })
            retireWorkActivityCopies(existing.tabId)
            const coOwnerRead = chat.co_owner_read === true ? true : undefined
            if (existing.metadata?.agentProfileTabOwnerID !== chat.tab_owner_id || existing.metadata?.agentProfileTabOwnerName !== chat.tab_owner_name || existing.metadata?.agentProfileTabCanWrite !== chat.can_write || existing.metadata?.agentProfileCoOwnerRead !== coOwnerRead) state.setTabMetadata(existing.tabId, { agentProfileTabOwnerID: chat.tab_owner_id, agentProfileTabOwnerName: chat.tab_owner_name, agentProfileTabCanWrite: chat.can_write, agentProfileCoOwnerRead: coOwnerRead })
            if (JSON.stringify(existing.metadata?.agentProfileOnlineProject ?? null) !== JSON.stringify(chat.online_project ?? null)) {
              state.setTabMetadata(existing.tabId, { agentProfileOnlineProject: chat.online_project })
            }
            // A tab this browser kept from before the project's product changed still names the old one, which hides it
            // from this strip; the server's list decides which project and product the chat is in.
            if (existing.metadata?.agentProfileConversationKey !== chat.conversation_key || !!existing.metadata?.agentProfileIsDefaultAgent !== (chat.is_default_agent === true) || existing.metadata?.agentProfileId !== profileId || existing.metadata?.agentProfileProjectId !== projectId) state.setTabMetadata(existing.tabId, { agentProfileTabOwnerID: chat.tab_owner_id,
            agentProfileTabOwnerName: chat.tab_owner_name,
            agentProfileTabCanWrite: chat.can_write,
            agentProfileCoOwnerRead: coOwnerRead,
            agentProfileConversationKey: chat.conversation_key, agentProfileIsDefaultAgent: chat.is_default_agent === true, agentProfileId: profileId, agentProfileProjectId: projectId })
            if (chat.agent_id) {
              state.setTabMetadata(existing.tabId, { agentProfileEngine: chat.provider, agentProfileModelID: chat.model_id, agentProfileConnectionID: chat.connection_id, agentProfileChatProvider: chat.provider, agentProfileChatConnectionID: chat.connection_id })
            }
            if (existing.name !== chat.name) state.renameTab(existing.tabId, chat.name)
            if ((existing.metadata?.agentProfileTabPosition || 0) !== (chat.position || 0) || (existing.metadata?.agentProfileTabPinned !== false) !== (chat.pinned !== false)) state.setTabMetadata(existing.tabId, { agentProfileTabPosition: chat.position || 0, agentProfileTabPinned: chat.pinned !== false })
            continue
          }
          const previousActive = state.activeTabId
          const tabId = await state.createChatTab(chat.name, {
            ...primary.metadata,
            // A Mac Crew's tabs are the Mac's, like its Main.
            agentProfileChatLocation: chat.chat_location === 'mac' ? 'mac' : undefined,
            agentProfileOnlineProject: chat.online_project,
            agentProfileIsDefaultAgent: chat.is_default_agent === true,
            agentProfileBuilder: false,
            agentProfileTabOwnerID: chat.tab_owner_id,
            agentProfileTabOwnerName: chat.tab_owner_name,
            agentProfileTabCanWrite: chat.can_write,
            agentProfileCoOwnerRead: chat.co_owner_read === true ? true : undefined,
            agentProfileConversationKey: chat.conversation_key,
            agentProfileConversationId: chat.conversation_id,
            agentProfileTabPosition: chat.position || 0,
            agentProfileTabPinned: chat.pinned !== false,
            ...(chat.agent_id ? { agentProfileEngine: chat.provider, agentProfileModelID: chat.model_id, agentProfileConnectionID: chat.connection_id, agentProfileChatProvider: chat.provider, agentProfileChatConnectionID: chat.connection_id } : {}),
            agentProfileMCPSelectionInitialized: true,
          }, chat.session_id, { activate: false })
          useChatStore.getState().renameTab(tabId, chat.name)
          useChatStore.getState().setTabConfig(tabId, {
            selectedServers: primary.config.selectedServers,
            selectedSkills: primary.config.selectedSkills,
          })
          const previous = previousActive ? state.chatTabs[previousActive] : undefined
          if (previous?.metadata?.isViewOnly && previous.sessionId === chat.session_id) useChatStore.getState().switchTab(tabId)
          retireWorkActivityCopies(tabId)
        }
        // Publish the complete strip without waiting for each conversation's
        // transcript. ChatArea loads history only when that tab is selected.
        if (cancelled || !isChatIdentityCurrent(identity)) return
        setListed(listed)
        setRestoredList(listCacheKey)
        markSidebarTabsRestored(tabScope, listed.map(chat => chat.conversation_key))
        const currentState = useChatStore.getState()
        const active = currentState.activeTabId ? currentState.chatTabs[currentState.activeTabId] : undefined
        const destination = currentProductRoute()
        // A link with no agent, or to an agent that is gone, opens the person's most recent agent, never an implicit
        // Main (owner, 25 Nov, #4046).
        const recent = [...listed].filter(chat => chat.can_write !== false)
          .sort((a, b) => (b.last_message_at || '').localeCompare(a.last_message_at || ''))[0] ?? listed[0]
        const recentTab = recent && Object.values(currentState.chatTabs).find(tab => tab.metadata?.agentProfileConversationKey === recent.conversation_key)
        if (!canonicalTabId && !hasQueuedWorkSession(projectId) && (!active || !belongsToWorkProject(active, projectId)) && destination?.id === projectId && !destination.agent) {
          if (recentTab) activateTab(recentTab.tabId)
        }
        // A different Crew's link can be checking access while this strip is
        // still mounted. Only consume an agent deep link for this Crew.
        const route = currentProductRoute()
        const requestedAgent = route?.surface === profileId && route.id === projectId ? new URLSearchParams(window.location.search).get('agent') : null
        if (requestedAgent) {
          const wanted = workConversationKey(projectId, requestedAgent)
          const tab = Object.values(useChatStore.getState().chatTabs).find(item => belongsToWorkProject(item, projectId) && !item.metadata?.isViewOnly && item.metadata?.agentProfileConversationKey === wanted)
          const available = requestedAgent === 'main' || listed.some(chat => chat.conversation_key === wanted)
          if (tab && available) {
            if (useChatStore.getState().activeTabId !== tab.tabId) activateTab(tab.tabId)
          } else if (!available) {
            // The fresh server list no longer contains the requested chat.
            // Replace its stale route; do not wait forever for a removed tab.
            window.history.replaceState({}, '', productRoutePath({ ...route!, agent: undefined }))
            activateTab(recentTab?.tabId ?? canonicalTabId)
          }
        }

        const detail = queuedTeammateAgent(projectId)
        if (detail) {
          const tab = Object.values(useChatStore.getState().chatTabs).find(item => item.metadata?.agentProfileProjectId === projectId && (item.metadata.agentProfileTabCanWrite === false || !!item.metadata.agentProfileOnlineProject) && (!detail.owner || item.metadata.agentProfileTabOwnerID === detail.owner || (!!item.metadata.agentProfileOnlineProject && detail.owner.startsWith(`${item.metadata.agentProfileTabOwnerID}/`))) && (item.metadata.agentProfileConversationKey === detail.key || item.metadata.agentProfileConversationKey?.endsWith(`:team:${detail.key}`)))
          if (!tab && detail !== wantedAgent) refreshRequested = true
          else doneQueuedTeammateAgent(detail)
          if (tab) openAgentTab(tab.tabId)
          else if (detail === wantedAgent) {
            reportClientEvent('screen_error', { project: projectId, conversation: detail.key, detail: `team_agent_unavailable owner=${detail.owner || 'none'}` })
            useChatStore.getState().addToast('This agent’s chat is not available. Refresh the Team and try again.', 'error')
          }
        }

        const queuedSession = takeQueuedWorkSession(projectId)
        if (queuedSession) {
          const tab = Object.values(useChatStore.getState().chatTabs).find(
            item => belongsToWorkProject(item, projectId) && !item.metadata?.isViewOnly && item.sessionId === queuedSession.sessionId,
          )
          if (tab) openAgentTab(tab.tabId)
        }

      } catch {
        // The list is a convenience; the next pass tries again.
      } finally {
        busy = false
        if (refreshRequested && !cancelled) { refreshRequested = false; void sync(true) }
      }
    }
    const onTeamAgent = (event: Event) => {
      const detail = (event as CustomEvent<{projectId:string;key:string;owner?:string}>).detail
      if (detail?.projectId !== projectId) return
      const queued = queuedTeammateAgent(projectId)
      if (queued?.key !== detail.key || queued.owner !== detail.owner) queueTeammateAgent(detail)
      void sync(true)
    }
    const onAgentsRefresh = (event: Event) => {
      const detail = (event as CustomEvent<{ projectId?: string }>).detail
      if (detail?.projectId === projectId) void sync(true)
    }
    window.addEventListener('agentworks:open-team-agent', onTeamAgent)
    window.addEventListener('crew-agents-refresh', onAgentsRefresh)
    window.addEventListener(LINKED_PROJECTS_CHANGED_EVENT, onAgentsRefresh)
    const unliveGroups = liveFeed.subscribe(['agent_groups'], null, () => { void sync(true) }, projectId)
    syncRef.current = () => sync(true)
    void sync()
    const timer = window.setInterval(() => { void sync(true) }, 15000)
    // An unnamed chat gets its name from the server within seconds of its first message: look sooner for a while.
    const naming = window.setInterval(() => { if (Date.now() < namingUntil.current) void sync(true) }, 3000)
    const onFocus = () => { void sync(true) }
    window.addEventListener('focus', onFocus)
    // Create can select the new Crew before its native copy finishes. The
    // subsequent agent deep link must refresh this already-mounted strip too.
    const onHistory = () => {
      const route = currentProductRoute()
      if (route?.surface !== profileId || route.id !== projectId) return
      const key = workConversationKey(projectId, route.agent)
      const state = useChatStore.getState()
      const existing = Object.values(state.chatTabs).find(tab => belongsToWorkProject(tab, projectId) && !tab.metadata?.isViewOnly && tab.metadata?.agentProfileConversationKey === key)
      if (existing) { if (state.activeTabId !== existing.tabId) activateTab(existing.tabId); return }
      void sync()
    }
    window.addEventListener('popstate', onHistory)
    return () => {
      cancelled = true
      window.clearInterval(naming); window.clearInterval(timer)
      unliveGroups()
      window.removeEventListener('agentworks:open-team-agent', onTeamAgent)
      window.removeEventListener('crew-agents-refresh', onAgentsRefresh)
      window.removeEventListener(LINKED_PROJECTS_CHANGED_EVENT, onAgentsRefresh)
      window.removeEventListener('focus', onFocus)
      window.removeEventListener('popstate', onHistory)
    }
  }, [allowSideChats, canonicalTabId, profileId, projectId, projectSession, listCacheKey, tabScope])
  // An agent here that saved its name or purpose (set_my_agent_identity): list again so every place shows it now.
  const watchedSessions = [canonicalSessionId, ...(listed || []).map(chat => chat.session_id)].filter((id): id is string => !!id).join(' ')
  useEffect(() => {
    if (!allowSideChats || !watchedSessions) return
    const sessions = watchedSessions.split(' ')
    const seen = new Map<string, PollingEvent[]>()
    const check = (tabEvents: Record<string, PollingEvent[]>, initial: boolean) => {
      let saved = false
      for (const id of sessions) {
        const events = tabEvents[id] || []
        const before = seen.get(id)
        if (before === events) continue
        seen.set(id, events)
        if (initial || !before) continue
        const fresh = events.length > before.length && events[before.length - 1] === before[before.length - 1] ? events.slice(before.length) : events.slice(-20)
        if (fresh.some(agentIdentitySaved)) saved = true
      }
      if (saved) void syncRef.current()
    }
    check(useChatStore.getState().tabEvents, true)
    return useChatStore.subscribe(state => check(state.tabEvents, false))
  }, [allowSideChats, watchedSessions])
  const openImportedChat = async (chat: ImportedLocalChat) => {
    const state = useChatStore.getState()
    const primary = projectSeed
    let tab = Object.values(state.chatTabs).find(item => item.metadata?.agentProfileConversationKey === chat.conversation_key)
    if (!tab) {
      const id = await state.createChatTab(chat.name, {
        ...primary.metadata,
        agentProfileIsDefaultAgent: false, agentProfileBuilder: false,
        agentProfileConversationKey: chat.conversation_key, agentProfileConversationId: chat.conversation_id,
        agentProfileChatLocation: undefined, agentProfileTabCanWrite: true,
        agentProfileEngine: chat.engine, agentProfileModelID: chat.model_id,
        agentProfileConnectionID: chat.connection_id,
        agentProfileChatProvider: chat.provider, agentProfileChatConnectionID: chat.connection_id,
        agentProfileChatModelOverride: true, agentProfileMCPSelectionInitialized: true,
      }, chat.session_id)
      state.setTabConfig(id, { selectedServers: primary.config.selectedServers, selectedSkills: primary.config.selectedSkills })
      tab = useChatStore.getState().chatTabs[id]
    }
    setListed(current => [...(current || []).filter(row => row.conversation_key !== chat.conversation_key), { ...chat, can_write: true, pinned: true }])
    if (!tab) throw new Error('Could not open the imported chat. Try again.')
    openAgentTab(tab.tabId)
    // A new tab loads saved messages only on page load; show the imported history now.
    if (useChatStore.getState().getTabEvents(chat.session_id).length === 0) {
      void hydrateTabEvents(chat.session_id, { workspacePath: primary.metadata?.agentProfileWorkspace, preferChatHistory: true, fallbackToChatHistory: true })
        .catch(err => console.error('[LOCAL_PROJECT] imported chat history load failed', err))
    }
    void syncRef.current()
  }
  // A chat brought in from the Bring in a folder sheet (#7241). On a machine or online (#6764) the machine's own list
  // gives the tab its place, and it opens as New agent there does.
  const openImportedChatRef = useRef(openImportedChat)
  openImportedChatRef.current = openImportedChat
  useEffect(() => {
    const opened = (event: Event) => {
      const { projectId: target, place, chat } = (event as CustomEvent<ImportedFolderChat>).detail || {}
      if (target !== projectId || !chat) return
      if (!place) { void openImportedChatRef.current(chat).catch(err => console.error('[LOCAL_PROJECT] imported chat open failed', err)); return }
      if (place.connection) registerRemoteSession(chat.session_id, place.connection)
      void keepOnlinePlaceChat(projectId, place.id, chat.conversation_key).then(() => {
        window.dispatchEvent(new CustomEvent('agentworks:open-team-agent', { detail: { projectId, key: chat.conversation_key } }))
      })
    }
    window.addEventListener(FOLDER_CHAT_IMPORTED_EVENT, opened)
    return () => window.removeEventListener(FOLDER_CHAT_IMPORTED_EVENT, opened)
  }, [projectId])
  return <><AgentRemovalDialog projectId={projectId} /><ProjectAgentTabs welcomeProject={projectSession} nativeHeader={nativeHeader} tabs={tabs} listed={listed || []} listedLoaded={listed !== null} restoringTabs={allowSideChats && restoredList !== listCacheKey} canonicalTabId={canonicalTabId} projectName={projectName} hideAddAgent={hideAddAgent} startChat={mine === 'start'} importMcpRequested={mine === 'importMcp'} onRequestHandled={onRequestHandled} projectId={projectId}
    allowSideChats={allowSideChats} opening={opening} surface="work" onOpenIdentity={onOpenIdentity}
    onImportLocalChat={localImportProject === projectId || otherChatsProject === projectId ? () => setImportLocalChat(true) : undefined} canImportMcp={mcpImportProject === projectId} checkingLocalImport={localImportProject === null} projectActionReady={projectActionReady} projectActivity={projectActivity}
    onDiscoverSkills={allowSideChats ? () => setDiscoverSkills(true) : undefined}
    onSelectTab={selectTab} onCloseTab={closeProjectTab} onDiscardEmptyTab={discardEmptyProjectTab} onRename={renameSideChat} onOpen={openSideChat}
    onReopen={async chat => {
      // The list pass opens a tab for every agent the server lists; then switch to this one.
      await syncRef.current()
      const tab = Object.values(useChatStore.getState().chatTabs).find(item => item.metadata?.agentProfileConversationKey === chat.conversation_key)
      if (!tab) throw new Error('Could not open this agent. Try again.')
      openAgentTab(tab.tabId)
    }}
    onOrder={async keys => {
      const place = listedElsewhere.find(chat => chat.conversation_key === keys[0])?.online_project
      const rows = await agentApi.orderAgentProfileSideChats(profileId, place?.id ?? projectId, keys, place?.connection)
      if (place) await syncRef.current()
      else applyServerOrder(rows)
    }}
    onForkParent={async (key, parentKey, makeWorker) => {
      const place = listedElsewhere.find(chat => chat.conversation_key === key)?.online_project
      const rows = await agentApi.setAgentForkParent(profileId, place?.id ?? projectId, key, parentKey, Boolean(makeWorker), place?.connection)
      if (place) await syncRef.current()
      else applyServerOrder(rows)
    }}
    onSetWorker={async (key, sessionId, on) => {
      // The left menu's Worker item saves the same switch as the chat's mode menu; the row shows what the server saved.
      const view = await changeChatContext(sessionId, { worker: on })
      if (view?.worker) setListed(current => current && current.map(chat => chat.conversation_key === key ? { ...chat, worker: view.worker!.on } : chat))
    }}
    onSetSidebarHidden={async (key, hidden) => {
      const identity = captureChatIdentity()
      const rows = await agentApi.pinAgentProfileSideChat(profileId, listedElsewhere.find(chat => chat.conversation_key === key)?.online_project?.id ?? projectId, key, !hidden)
      if (!isChatIdentityCurrent(identity)) return
      const saved = rows.find(row => row.conversation_key === key && row.can_write !== false)
      if (!saved || typeof saved.pinned !== 'boolean') throw new Error('Sidebar preference unavailable')
      // The pin response is for one preference. Keep the current Main and teammate rows intact.
      setListed(current => current?.map(row => row.conversation_key === key ? { ...row, pinned: saved.pinned } : row) ?? null)
      const state = useChatStore.getState()
      const tab = Object.values(state.chatTabs).find(item => matchesWorkConversation(item, profileId, projectId, key))
      if (tab) state.setTabMetadata(tab.tabId, { agentProfileTabPinned: saved.pinned })
    }} />
    {importLocalChat && <LocalChatPicker key={projectId} projectId={projectId} connection={sshImportConnection} machineLabel={projectSSHConnection?.name} otherOnly={localImportProject !== projectId} onClose={() => setImportLocalChat(false)} onImported={openImportedChat} />}
    {discoverSkills && <DiscoverSkillsDialog key={projectSession.workspacePath} workspacePath={projectSession.workspacePath} close={() => setDiscoverSkills(false)} />}
  </>
}

function WorkTopBarControl({
  product,
  sessions,
  selected,
  onSelect,
  onNewProject,
  creating,
  canCreate,
}: {
  product: ProjectProductConfig
  sessions: WorkSession[]
  selected: WorkSession | null
  onSelect: (session: WorkSession) => void
  onNewProject: () => void
  creating: boolean
  /** The account may create in this product (PLAT-767). */
  canCreate: boolean
}) {
  const [open, setOpen] = useState(false)

  return (
    <TopBarEntitySelector
      dataTour="crew-selector"
      label={selected?.title}
      leading={selected ? <EntityIdentityIcon label={selected.title} /> : undefined}
      compactOnNarrow
      title={selected ? `${selected.title}${selected.shared ? ` · shared by ${ownerShortName(selected.shared.ownerUsername || '') || 'a teammate'}` : ''}` : `${sessions.length ? 'Choose a' : 'New'} ${product.itemNoun}`}
      placeholder={`${sessions.length ? 'Choose a' : 'New'} ${product.itemNoun}`}
      open={open}
      onToggle={() => setOpen(current => !current)}
      onClose={() => setOpen(false)}
      onAdd={onNewProject}
      addLabel={`New ${product.itemNoun}`}
      addTitle={canCreate ? `New ${product.itemNoun}` : `Your account cannot create a ${product.itemNoun}. Ask an administrator to allow it.`}
      addDisabled={creating || !canCreate}
    >
      <div role="menu" aria-label="Projects" className="max-h-96 space-y-1 overflow-y-auto p-2">
        {sessions.length === 0 ? (
          <div className="p-2 text-center text-sm text-gray-500 dark:text-gray-400">No projects yet. Use + to create one.</div>
        ) : (<>
          {sessions.filter(session => !session.shared).map(session => (
            <div
              key={`${session.product}:${session.id}`}
              className={`flex items-center rounded-md text-sm transition-colors ${session.product === selected?.product && session.id === selected?.id ? 'bg-blue-100 text-blue-900 dark:bg-blue-900/30 dark:text-blue-100' : 'text-gray-700 hover:bg-gray-100 dark:text-gray-300 dark:hover:bg-slate-700'}`}
            >
              <button
                type="button"
                role="menuitemradio"
                aria-checked={session.product === selected?.product && session.id === selected?.id}
                onClick={() => { onSelect(session); setOpen(false) }}
                className="min-w-0 flex-1 p-2 text-left"
              >
                <span className="flex items-center gap-2">
                  <EntityIdentityIcon label={session.title} />
                  <span className="min-w-0">
                    <span className="block truncate font-medium">{session.title}</span>
                  </span>
                </span>
              </button>
            </div>
          ))}
          {/* Every Crew shared with you, Dashboards only included, as in the left sidebar (owner, 9 Nov); opening a
              Dashboards only Crew shows its dashboard. */}
          {sessions.some(session => session.shared) && (
            <div aria-hidden="true" className="px-2 pb-1 pt-2 text-[11px] font-semibold uppercase tracking-wider text-muted-foreground">
              Shared with you
            </div>
          )}
          {sessions.filter(session => session.shared).map(session => (
            <div
              key={`shared:${session.product}:${session.id}`}
              className={`flex items-center rounded-md text-sm transition-colors ${session.product === selected?.product && session.id === selected?.id ? 'bg-blue-100 text-blue-900 dark:bg-blue-900/30 dark:text-blue-100' : 'text-gray-700 hover:bg-gray-100 dark:text-gray-300 dark:hover:bg-slate-700'}`}
            >
              <button
                type="button"
                role="menuitemradio"
                aria-checked={session.product === selected?.product && session.id === selected?.id}
                onClick={() => { onSelect(session); setOpen(false) }}
                className="min-w-0 flex-1 p-2 text-left"
              >
                <span className="flex items-center gap-2">
                  <EntityIdentityIcon label={session.title} />
                  <span className="min-w-0">
                    <span className="block truncate font-medium">{session.title}</span>
                    <span className="block truncate text-xs text-muted-foreground">
                      {session.shared?.ownerUsername || session.shared?.ownerId || 'Another user'}
                    </span>
                  </span>
                </span>
              </button>
            </div>
          ))}
        </>)}
      </div>
    </TopBarEntitySelector>
  )
}

/** What a project's start page asked its tabs to do. */
type ProjectStartRequest = { projectId: string; destination?: string; firstMessage?: string; kind: 'start' | 'importChat' | 'importMcp' | 'skills'; /** The model picked on New for this new chat (owner, 15 Dec). */ runsOn?: RunsOnSelection }

function WorkSurfaceContent({ product }: { product: ProjectProductConfig }) {
  const { sessions, selected, select, create, remove, updateNativeAgentTools, updateDeveloperTools, updateSelections, updateIdentity, refresh, loading: sessionsLoading, remoteLoading, error: sessionsError } = useWorkSessions(product)
  const [projectRequest, setProjectRequest] = useState<ProjectStartRequest | null>(null)
  const requestFor = useCallback((kind: ProjectStartRequest['kind']) => { if (selected) setProjectRequest({ projectId: selected.id, kind }) }, [selected])
  const clearProjectRequest = useCallback(() => setProjectRequest(null), [])
  // Team onboarding's first task (#8644): a new chat of the person's own in this project, with the task as its first
  // message, even when they have no chats yet. The same start path as New.
  useEffect(() => {
    const start = (event: Event) => {
      const { projectId, text } = (event as CustomEvent<{ projectId?: string; text?: string }>).detail || {}
      if (projectId && text?.trim()) setProjectRequest({ projectId, kind: 'start', firstMessage: text, destination: getRawActiveWorkspaceId() })
    }
    window.addEventListener(START_PROJECT_CHAT_EVENT, start)
    return () => window.removeEventListener(START_PROJECT_CHAT_EVENT, start)
  }, [])
  // A failed location switch must not leave a draft armed for a later visit.
  useEffect(() => {
    if (!projectRequest?.firstMessage) return
    const cancel = () => {
      if (currentProductRoute()?.id !== projectRequest.projectId) clearProjectRequest()
    }
    const timeout = window.setTimeout(() => {
      clearProjectRequest()
      useChatStore.getState().addToast('Could not open the project. Your message was not sent.', 'error')
    }, 15000)
    window.addEventListener('popstate', cancel)
    return () => { window.clearTimeout(timeout); window.removeEventListener('popstate', cancel) }
  }, [projectRequest, clearProjectRequest])
  const [importAvailability, setImportAvailability] = useState<{ projectId: string; chats: boolean; otherChats?: boolean; mcp: boolean; folder?: string } | null>(null)
  const { tabId, canonicalTabId, projectReady, error: chatError } = useWorkChatTab(product, selected)
  // An empty project shows its welcome page; a starter there opens Create agent and its request waits for the new chat's message box.
  const welcome = useProjectWelcome(product.profileId === 'work' && !tabId ? selected?.id : undefined)
  const pendingStart = useRef('')
  useEffect(() => {
    const text = pendingStart.current
    if (!tabId || !text) return
    let tries = 0
    const timer = window.setInterval(() => { if (startInChat(tabId, text) || ++tries > 40) { pendingStart.current = ''; window.clearInterval(timer) } }, 150)
    return () => { pendingStart.current = ''; window.clearInterval(timer) }
  }, [tabId])
  // The empty project's first message (#4439) is sent in the new chat as soon as its message box is ready.
  const pendingSend = useRef('')
  useEffect(() => {
    const text = pendingSend.current
    if (!tabId || !text) return
    let tries = 0
    const timer = window.setInterval(() => {
      const sessionId = useChatStore.getState().chatTabs[tabId]?.sessionId || undefined
      const detail: { sessionId?: string; text: string; handled?: boolean } = { sessionId, text }
      if (sessionId) window.dispatchEvent(new CustomEvent(chatSendMessageEvent, { detail }))
      if (detail.handled || ++tries > 60) { pendingSend.current = ''; window.clearInterval(timer) }
    }, 150)
    return () => window.clearInterval(timer)
  }, [tabId])

  const [projectRefreshInteractionKinds, setProjectRefreshInteractionKinds] = useState<Set<string>>(() => new Set())
  useEffect(() => {
    let cancelled = false
    void loadAgentProfileInteractionKinds(product.profileId, 'product.refresh', product.profileVersion).then(kinds => {
      if (cancelled) return
      setProjectRefreshInteractionKinds(kinds)
    })
    return () => { cancelled = true }
  }, [product])
  // Product slash commands come from the same profile the provider options do,
  // and are cleared on unmount so leaving Crew does not leave its commands
  // offered in another product's chat.
  useEffect(() => {
    let cancelled = false
    void loadWorkProductCommands(product.profileId, product.profileVersion, product.noun)
      .then((commands) => { if (!cancelled) setProductCommands(toProductCommandDefinitions(commands)) })
      .catch(() => { if (!cancelled) setProductCommands([]) })
    return () => { cancelled = true; setProductCommands([]) }
  }, [product])
  const [creating, setCreating] = useState(false)
  const [createOpen, setCreateOpen] = useState(false)
  const [pluginSetup, setPluginSetup] = useState<{ workspace: string; current: () => boolean } | null>(null)
  const [setupDone, setSetupDone] = useState<{ projectId: string; results: FolderSetupResult[] } | null>(null)
  // New project: Import a chat lists the chosen folder's chats (owner, 28 Nov: only after a folder is chosen).
  const startWorkspace = useWorkspaceConnectionStore(state => state.profiles.find(profile => profile.id === state.activeWorkspaceId))
  // An existing folder can be chosen only in the app on this computer; elsewhere the server makes the folder.
  const startCanChooseFolder = isLocalDeployment() && getActiveWorkspaceProfile().type === 'local'
  const startPlace = startCanChooseFolder ? 'This Mac' : startWorkspace?.type === 'remote' ? startWorkspace.name : 'Server'
  // A project on an SSH machine runs there, not on this Mac: its start page names the machine.
  const startSSHMachine = useConnectedWorkStore(state => state.connections.find(item => item.kind === 'ssh' && item.id === selected?.connectionId))
  // In the Mac app, New project can also make the project on a server or SSH machine this Mac is connected to (#4491, #6258).
  const connections = useConnectedWorkStore(useShallow(state => state.connections))
  const inventory = useConnectedWorkStore(state => state.inventory)
  const inventoryCurrent = useConnectedWorkStore(state => isChatIdentityCurrent(state.identity))
  const startServers = useMemo<StartServer[]>(() => startCanChooseFolder
    ? connections.filter(connection => connection.id !== 'local').map(connection => ({
      id: connection.id,
      name: connection.name,
      online: inventory[connection.id]?.status === 'connected' || (connection.kind === 'ssh' && connection.ssh_state === 'online'),
      kind: connection.kind,
      sshTarget: connection.ssh?.target,
      sshUser: connection.ssh?.remote_user,
      sshState: connection.ssh_state,
      sshError: connection.ssh_error,
    }))
    : [], [startCanChooseFolder, connections, inventory])
  const startPinned = useProjectMenuHistoryStore(state => state.pinned[connectedWorkHistoryScope()])
  const startProjects = useMemo<FolderProject[]>(() => {
    if (!createOpen) return []
    const local: FolderProject[] = sessions.filter(item => item.product === 'work' && !item.shared && !item.connectionId)
      .map(item => ({ id: item.id, name: item.title, folder: item.folder, place: startPlace }))
    const remote = (inventoryCurrent ? startServers : []).flatMap(server => {
      const list = inventory[server.id]
      if (!server.online || list?.status !== 'connected') return []
      return addExistingProjectRoutes(local, server, list.projects)
    })
    // Match inventory by destination, never by display name. A linked copy already
    // listed under a local project is not a separate thread destination.
    const unique = new Map<string, FolderProject>()
    for (const row of [...local, ...remote]) unique.set(JSON.stringify([row.connection, row.id]), row)
    // Pinned projects first, in the left menu's pinned order (owner, 15 Dec), then the rest by name.
    const pinnedOrder = new Map((startPinned || []).map((key, index) => [key, index]))
    const localConnection = getRawActiveWorkspaceId()
    const pinIndex = (row: FolderProject) => pinnedOrder.get(connectedProjectKey(row.connection || localConnection, 'crew', row.id)) ?? Infinity
    return [...unique.values()].sort((a, b) => pinIndex(a) - pinIndex(b) || a.name.localeCompare(b.name) || a.place.localeCompare(b.place) || a.id.localeCompare(b.id))
  }, [createOpen, sessions, startServers, inventory, inventoryCurrent, startPlace, startPinned])
  useEffect(() => { if (createOpen && startCanChooseFolder) void useConnectedWorkStore.getState().refresh() }, [createOpen, startCanChooseFolder])
  // Choosing another project leaves the start page.
  useEffect(() => { setCreateOpen(false) }, [selected?.id])
  // Opening any chat or project from the menu leaves New project, also the one already open behind it (owner, 28 Nov).
  useEffect(() => {
    const leave = () => setCreateOpen(false)
    // agentworks:open-agent-chat: the chat behind it has the address already, so nothing navigates (#6790).
    const events = [APP_PRODUCT_OPEN_EVENT, 'popstate', 'product-navigation-changed', 'agentworks:open-agent-chat']
    events.forEach(event => window.addEventListener(event, leave))
    return () => events.forEach(event => window.removeEventListener(event, leave))
  }, [])
  // With no project selected the address is /projects, which shows the Projects page unless New project is open (#5228).
  const createOpenSeen = useRef(createOpen)
  useEffect(() => {
    if (createOpenSeen.current === createOpen) return
    createOpenSeen.current = createOpen
    useCommandDialogStore.getState().setNewProjectOpen(createOpen)
  }, [createOpen])
  useEffect(() => () => useCommandDialogStore.getState().setNewProjectOpen(false), [])
  const [deleteCandidate, setDeleteCandidate] = useState<WorkSession | null>(null)
  const [deletingProjectId, setDeletingProjectId] = useState<string | null>(null)
  const [deleteError, setDeleteError] = useState<string | null>(null)
  const [justPinnedProject, setJustPinnedProject] = useState<{ projectId: string; scope: string; key: string } | null>(null)
  const justPinnedIsPinned = useProjectMenuHistoryStore(state =>
    justPinnedProject ? (state.pinned[justPinnedProject.scope] || []).includes(justPinnedProject.key) : false
  )
  useEffect(() => {
    if (justPinnedProject && selected?.id && selected.id !== justPinnedProject.projectId) {
      setJustPinnedProject(null)
    }
  }, [justPinnedProject, selected?.id])
  const [chatOpen, setChatOpen] = useState(true)
  const rightPanelDefault = useAppearanceStore(state => (state.preview ?? state.current).layout?.right_panel_open)
  const appearanceScope = useAppearanceStore(state => state.scope)
  const [panelOpen, setPanelOpen] = useThemePanelDefault(rightPanelDefault, JSON.stringify([appearanceScope, product.profileId, selected?.id]))
  const isMobile = useMobileViewport()
  const [mobilePane, setMobilePane] = useState<'chat' | 'workspace'>('chat')
  // On a phone, opening an agent (from the drawer or a shortcut) shows its chat.
  useEffect(() => { if (isMobile && tabId) setMobilePane('chat') }, [isMobile, tabId])
  const openChatPane = useCallback(() => { setChatOpen(true); setMobilePane('chat') }, [])
  // A stable personal-theme hook for the right workspace panel (#4075); presentation only.
  const rightPanelShown = isMobile ? mobilePane === 'workspace' : panelOpen
  useEffect(() => {
    const root = document.documentElement
    root.dataset.rightPanelOpen = rightPanelShown ? 'true' : 'false'
    return () => { delete root.dataset.rightPanelOpen }
  }, [rightPanelShown])
  const pageReloadRef = useRef<boolean | null>(null)
  if (pageReloadRef.current === null) pageReloadRef.current = isBrowserReload()
  const [workspaceView, setWorkspaceView] = useState<WorkWorkspaceView>(() => {
    const initialRoute = currentProductRoute()
    const normalized = initialRoute?.surface === product.profileId && initialRoute.id && initialRoute.id === selected?.id
      ? normalizeWorkWorkspaceView(initialRoute.view)
      : null
    const target = normalized ? ({ share: 'share', slack: isLocalDeployment() ? 'slack-account' : 'slack-bot', dashboards: 'dashboards' } as Record<string, string>)[initialRoute?.view ?? ''] : undefined
    return resolveWorkInitialView({
      routeLink: normalized ? { view: normalized, target } : null,
      defaultView: product.defaultView,
      isRunMode: isWorkSessionRun(selected),
      reload: Boolean(pageReloadRef.current),
    })
  })
  const [accessPageOpen, setAccessPageOpen] = useState(false)
  useEffect(() => { if (workspaceView !== 'mcp') setAccessPageOpen(false) }, [workspaceView])
  const [viewNavigationRevision, setViewNavigationRevision] = useState(0)
  const conversationKey = useChatStore(state => tabId ? state.chatTabs[tabId]?.metadata?.agentProfileConversationKey : undefined)
  const requestedRoute = currentProductRoute()
  const selectedAgent = selected && conversationKey?.startsWith(`${selected.id}:chat:`) ? conversationKey.slice(`${selected.id}:chat:`.length)
    : selected && conversationKey?.startsWith(`${selected.id}:schedule:`) ? conversationKey.slice(selected.id.length + 1)
    : selected && conversationKey === selected.id ? 'main'
      : requestedRoute?.surface === product.profileId && requestedRoute.id === selected?.id ? requestedRoute.agent : undefined
  // Right-pane sub-views (Team, Remote Control, Artifacts, MCPs, Changes, etc.) are transient from the Project Menu
  // (context), so keep the URL scoped to project + agent and always land cleanly on Project Menu on refresh (#5892).
  useProductUrlView(product.profileId, { id: selected?.id, view: undefined, agent: selectedAgent }, viewNavigationRevision)
  const pendingWorkflowRun = useWorkflowRunNavigation(state => state.target)
  const pendingWorkView = useProductSurfaceStore(state => state.pendingWorkView)
  const setPendingWorkView = useProductSurfaceStore(state => state.setPendingWorkView)
  const [workspaceViewRefresh, setWorkspaceViewRefresh] = useState(0)
  const [enabledWorkspacePanels, setEnabledWorkspacePanels] = useState<Set<string> | undefined>()
  const splitLayoutRef = useRef<HTMLDivElement>(null)
  const [splitRatio, setSplitRatioState] = useState(() => readWorkSplitRatio(selected?.id))
  const splitRatioRef = useRef(splitRatio)
  const [sidePaneWidth, setSidePaneWidth] = useState<number | null>(() => {
    try {
      const raw = window.localStorage.getItem('work_side_pane_width_v1')
      const n = raw ? Number(raw) : NaN
      return Number.isFinite(n) && n >= 300 ? n : null
    } catch { return null }
  })
  const startSidePaneResize = useCallback((event: React.PointerEvent<HTMLDivElement>) => {
    const container = splitLayoutRef.current
    if (!container) return
    event.preventDefault()
    const rect = container.getBoundingClientRect()
    const maxWidth = Math.max(320, rect.width - 280)
    const onMove = (moveEvent: PointerEvent) => {
      const next = Math.max(300, Math.min(maxWidth, Math.round(rect.right - moveEvent.clientX)))
      setSidePaneWidth(next)
      try { window.localStorage.setItem('work_side_pane_width_v1', String(next)) } catch { /* ignore */ }
    }
    const onUp = () => {
      window.removeEventListener('pointermove', onMove)
      window.removeEventListener('pointerup', onUp)
      window.removeEventListener('pointercancel', onUp)
    }
    window.addEventListener('pointermove', onMove)
    window.addEventListener('pointerup', onUp)
    window.addEventListener('pointercancel', onUp)
  }, [])
  const resetSidePaneWidth = useCallback(() => {
    setSidePaneWidth(null)
    try { window.localStorage.removeItem('work_side_pane_width_v1') } catch { /* ignore */ }
  }, [])
  const [codeSplitRatio, setCodeSplitRatio] = useState<number>(() => {
    try {
      const raw = window.localStorage.getItem('work_code_split_ratio_v1')
      const n = raw ? Number(raw) : NaN
      return Number.isFinite(n) && n >= MIN_CODE_CHAT_RATIO && n <= MAX_CODE_CHAT_RATIO ? n : DEFAULT_CODE_SPLIT_RATIO
    } catch { return DEFAULT_CODE_SPLIT_RATIO }
  })
  const startCodePaneResize = useCallback((event: React.PointerEvent<HTMLDivElement>) => {
    const container = splitLayoutRef.current
    if (!container) return
    event.preventDefault()
    const rect = container.getBoundingClientRect()
    const onMove = (moveEvent: PointerEvent) => {
      const next = clampCodeSplitRatio((moveEvent.clientX - rect.left) / Math.max(rect.width, 1), rect.width)
      setCodeSplitRatio(next)
      try { window.localStorage.setItem('work_code_split_ratio_v1', String(next)) } catch { /* ignore */ }
    }
    const onUp = () => {
      window.removeEventListener('pointermove', onMove)
      window.removeEventListener('pointerup', onUp)
      window.removeEventListener('pointercancel', onUp)
    }
    window.addEventListener('pointermove', onMove)
    window.addEventListener('pointerup', onUp)
    window.addEventListener('pointercancel', onUp)
  }, [])
  const resetCodePaneWidth = useCallback(() => {
    setCodeSplitRatio(DEFAULT_CODE_SPLIT_RATIO)
    try { window.localStorage.removeItem('work_code_split_ratio_v1') } catch { /* ignore */ }
  }, [])
  const [teamHubSplitRatio, setTeamHubSplitRatio] = useState<number>(() => {
    try {
      const raw = window.localStorage.getItem('work_team_hub_split_ratio_v1')
      const n = raw ? Number(raw) : NaN
      return Number.isFinite(n) && n >= 0.15 && n <= 0.85 ? n : DEFAULT_TEAM_HUB_SPLIT_RATIO
    } catch { return DEFAULT_TEAM_HUB_SPLIT_RATIO }
  })
  const startTeamHubPaneResize = useCallback((event: React.PointerEvent<HTMLDivElement>) => {
    const container = splitLayoutRef.current
    if (!container) return
    event.preventDefault()
    const rect = container.getBoundingClientRect()
    const onMove = (moveEvent: PointerEvent) => {
      const next = clampWorkSplitRatio((moveEvent.clientX - rect.left) / Math.max(rect.width, 1), rect.width)
      setTeamHubSplitRatio(next)
      try { window.localStorage.setItem('work_team_hub_split_ratio_v1', String(next)) } catch { /* ignore */ }
    }
    const onUp = () => {
      window.removeEventListener('pointermove', onMove)
      window.removeEventListener('pointerup', onUp)
      window.removeEventListener('pointercancel', onUp)
    }
    window.addEventListener('pointermove', onMove)
    window.addEventListener('pointerup', onUp)
    window.addEventListener('pointercancel', onUp)
  }, [])
  const resetTeamHubPaneWidth = useCallback(() => {
    setTeamHubSplitRatio(DEFAULT_TEAM_HUB_SPLIT_RATIO)
    try { window.localStorage.removeItem('work_team_hub_split_ratio_v1') } catch { /* ignore */ }
  }, [])
  // Team Hub opens full workspace width by default (#5684); clicking the left-edge Chat tab or a card Ask button
  // reopens chat side-by-side at 40/60, and leaving Team Hub resets back to full-width for the next visit.
  const [teamHubChatOpen, setTeamHubChatOpen] = useState(false)
  const expandedTeamHubRef = useRef(false)
  const handleOpenChat = useCallback(() => {
    if (expandedTeamHubRef.current) setTeamHubChatOpen(true)
    openChatPane()
  }, [openChatPane])
  const handleCloseWorkspace = useCallback(() => setPanelOpen(false), [setPanelOpen])
  const handleOpenWorkspace = useCallback(() => setPanelOpen(true), [setPanelOpen])
  // All split classes derive from the shared layout resolver: one decision
  // point for every flag combination (see workSurfaceLayoutResolver.ts).
  const [createError, setCreateError] = useState<string | null>(null)
  const showProviders = useLLMStore((state) => state.showLLMModal)
  const showSchedulesOverview = useAppStore(state => state.showSchedulesOverview)
  const adminPage = useAppStore(state => state.adminPage)
  const activeSessionId = useChatStore(state => tabId ? state.chatTabs[tabId]?.sessionId : undefined)
  const teammateIdentity = useTeammateChatIdentity(tabId)
  const terminalConversation = useShownTerminalConversation(selected?.id)
  const [projectHeader,setProjectHeader] = useState<{selection:typeof terminalConversation;status:ProjectChatStatus}>()
  const updateProjectHeader = useCallback((status:ProjectChatStatus) => setProjectHeader({selection:terminalConversation,status}), [terminalConversation])
  const projectStatus = projectHeader && projectHeader.selection === terminalConversation ? projectHeader.status : undefined
  const sidebarToolTab = useShownSidebarToolTab(selected?.id)
  useEffect(() => { if (terminalConversation || sidebarToolTab) openChatPane() }, [terminalConversation, sidebarToolTab, openChatPane])
  useEffect(() => {
    const onMoveRight = (event: Event) => {
      const detail = (event as CustomEvent<{ projectId?: string; tabId?: string; kind?: 'terminal' | 'preview' }>).detail
      if (!selected?.id || !detail?.tabId || detail.projectId !== selected.id) return
      useSidebarToolTabsStore.getState().removeTab(detail.projectId, detail.tabId)
      if (detail.kind === 'terminal') {
        setWorkspaceView('shell')
      } else {
        setWorkspaceViewTarget('files', 'dev_preview')
        setWorkspaceView('files')
      }
      setPanelOpen(true)
      setMobilePane('workspace')
    }
    window.addEventListener('agentworks:move-tool-tab-to-right', onMoveRight)
    return () => window.removeEventListener('agentworks:move-tool-tab-to-right', onMoveRight)
  }, [selected?.id])
  const legacyViewEvents = usePresentationEvents(activeSessionId ?? undefined, LEGACY_WORKFLOW_VIEW_KINDS as unknown as string[])
  const handleAppsSaved = useCallback(() => {
    void refresh().catch(() => useChatStore.getState().addToast('Apps saved. Refresh the project to update its chat tools.', 'error'))
  }, [refresh])
  const handledLegacyViewEvents = useRef<{ session?: string; count: number; since: number }>({ session: activeSessionId ?? undefined, count: legacyViewEvents.length, since: Date.now() })
  const selectWorkspaceView = useCallback((view: WorkWorkspaceView, navigation = true) => {
    const allowedView = isWorkWorkspaceViewEnabled(view, undefined) ? view : 'files'
    setWorkspaceView(allowedView)
    setPanelOpen(true)
    setMobilePane('workspace')
    if (navigation) {
      closeSidebarToolTab()
      setViewNavigationRevision(value => value + 1)
    }
  }, [])
  const handleMobilePaneChange = useCallback((pane: 'chat' | 'workspace') => {
    if (pane === 'chat') handleOpenChat()
    else selectWorkspaceView('context')
  }, [handleOpenChat, selectWorkspaceView])

  useEffect(() => {
    const open = (event: Event) => {
      const detail = (event as CustomEvent<{ workspacePath?: string; openPanel?: boolean }>).detail
      // Dashboard-internal navigation only changes the selected document.
      // Opening the panel is an explicit request from a clicked chat link.
      if (detail?.openPanel && detail.workspacePath === selected?.workspacePath) selectWorkspaceView('dashboard')
    }
    window.addEventListener(REPORT_SELECTION_EVENT, open)
    return () => window.removeEventListener(REPORT_SELECTION_EVENT, open)
  }, [selected?.workspacePath, selectWorkspaceView])

  // The server's can_build response keeps owners/co-owners in the Builder
  // workspace. People the Crew is only shared with use its dashboard.
  // A User of a server project gets their chat alone; the server says so (crew_setup_lock.go).
  const projectUser = useCrewProjectUser(product.profileId === 'work' ? selected?.id : undefined)
  const developerTools = useDeveloperTools(
    selected?.workspacePath,
    selected?.developerTools,
    product.profileId === 'work' && !!selected && !isWorkSessionRun(selected) && !projectUser,
  )
  const developerToolsActive = product.profileId !== 'work' || developerTools.active
  const showShell = product.hasTerminal && !isWorkSessionRun(selected) && !projectUser && developerToolsActive
  useEffect(() => {
    if (workspaceView === 'shell' && !showShell && !developerTools.loading) {
      selectWorkspaceView('context', false)
    }
  }, [workspaceView, showShell, developerTools.loading, selectWorkspaceView])
  // Ctrl+` opens the terminal, or closes the pane when the terminal is showing, as in code editors (owner, 20 Nov).
  // Capture phase, so the key reaches here before xterm turns it into a character for the shell.
  const shellShortcutAllowed = showShell && !!selected && !selected.shared && !projectUser
  useEffect(() => {
    if (!shellShortcutAllowed) return
    const onKey = (event: KeyboardEvent) => {
      if (!isTerminalShortcut(event)) return
      event.preventDefault()
      event.stopPropagation()
      if (panelOpen && workspaceView === 'shell') setPanelOpen(false)
      else selectWorkspaceView('shell')
    }
    window.addEventListener('keydown', onKey, true)
    return () => window.removeEventListener('keydown', onKey, true)
  }, [shellShortcutAllowed, panelOpen, workspaceView, selectWorkspaceView, setPanelOpen])
  // ⌘P and ⌘⇧F open the Files tab with its search box ready.
  const fileSearchAllowed = product.profileId === 'work' && !!selected && !selected.shared && !isWorkSessionRun(selected) && !projectUser
  useEffect(() => {
    if (!fileSearchAllowed) return
    const onKey = (event: KeyboardEvent) => {
      const mode = fileSearchShortcut(event)
      if (!mode) return
      event.preventDefault()
      event.stopPropagation()
      setWorkspaceViewTarget('files', 'browse')
      selectWorkspaceView('files')
      requestFileSearch(mode)
    }
    window.addEventListener('keydown', onKey, true)
    return () => window.removeEventListener('keydown', onKey, true)
  }, [fileSearchAllowed, selectWorkspaceView])
  // Right side follows the selected chat's place (#6730): when an online agent tab is active,
  // load its online project session and route folder-based right-pane requests to that server.
  const activeOnlineProject = useChatStore(state => tabId ? state.chatTabs[tabId]?.metadata?.agentProfileOnlineProject : undefined)
  // Team and Remote Control always belong to the project open in the left menu (owner, 9 Dec); only files, terminal and
  // the like follow the chat's place.
  const connectionsTarget = useWorkspaceViewTargetStore(state => state.workspaceViewTarget?.view === 'mcp' ? state.workspaceViewTarget.target : undefined)
  const mainProjectPage = Boolean(activeOnlineProject) && workspaceView === 'mcp' && isMainProjectPage(connectionsTarget, selected?.id)
  const activePlaceKind: 'mac' | 'online' | 'ssh' = activeOnlineProject ? activeOnlineProject.kind ?? 'online' : 'mac'
  const activeSSHConnection = useConnectedWorkStore(state =>
    activeOnlineProject?.kind === 'ssh' ? state.connections.find(item => item.id === activeOnlineProject.connection && item.kind === 'ssh') : undefined,
  )
  const activeSSHOfflineReason = activeOnlineProject?.kind === 'ssh' && activeSSHConnection?.ssh_state === 'offline'
    ? sshConnectionUnavailableReason(activeOnlineProject.connection)
    : undefined
  const activeOnlineKey = activeOnlineProject ? `${activeOnlineProject.connection}:${activeOnlineProject.id}` : ''
  const [remotePaneSessions, setRemotePaneSessions] = useState<Record<string, WorkSession>>({})
  const [remotePaneErrors, setRemotePaneErrors] = useState<Record<string, string>>({})
  const [remotePaneRetry, setRemotePaneRetry] = useState(0)
  const remotePaneSession = activeOnlineKey ? remotePaneSessions[activeOnlineKey] : undefined
  const remotePaneError = activeOnlineKey ? remotePaneErrors[activeOnlineKey] : undefined
  // Layout effect: set before the pane's own panels start their reads.
  useLayoutEffect(() => {
    setRemoteActivePaneProject(mainProjectPage ? undefined : activeOnlineProject?.id)
    return () => setRemoteActivePaneProject(undefined)
  }, [activeOnlineProject?.id, mainProjectPage])
  useEffect(() => {
    if (!activeOnlineProject) return
    let cancelled = false
    const place = activeOnlineProject.kind ?? 'online'
    if (activeOnlineProject.connection) registerRemoteProject(activeOnlineProject.id, activeOnlineProject.connection)
    setRemotePaneErrors(current => {
      if (!(activeOnlineKey in current)) return current
      const next = { ...current }
      delete next[activeOnlineKey]
      return next
    })
    if (activeOnlineProject.connection && onMacRemoteControl()) {
      // A phone on the Mac's Remote Control has the chat; the other place's files open on the Mac.
      setRemotePaneErrors(current => ({ ...current, [activeOnlineKey]: 'Open this project on your Mac to see its files there.' }))
      return
    }
    const load = activeOnlineProject.connection
      ? loadRemoteWorkSession(product, activeOnlineProject.id)
      : loadWorkSessionsIncludingShared(product).then(items => items.find(item => item.id === activeOnlineProject.id))
    void load
      .then(remote => {
        if (cancelled) return
        if (!remote) {
          const tunnelReason = place === 'ssh' ? sshConnectionUnavailableReason(activeOnlineProject.connection) : undefined
          const reason = tunnelReason || 'project_not_found'
          console.warn('[CREW_PLACE]', { event: 'place_load_failed', project: selected?.id || '', tab: tabId || '', place, target_project: activeOnlineProject.id, connection: activeOnlineProject.connection, reason })
          setRemotePaneErrors(current => ({ ...current, [activeOnlineKey]: tunnelReason || `Could not reach ${activeOnlineProject.name}.` }))
          return
        }
        setRemotePaneSessions(current => ({ ...current, [activeOnlineKey]: remote }))
      })
      .catch(cause => {
        if (cancelled) return
        const tunnelReason = place === 'ssh' ? sshConnectionUnavailableReason(activeOnlineProject.connection) : undefined
        const reason = tunnelReason || (cause instanceof Error ? cause.message : 'unreachable')
        console.warn('[CREW_PLACE]', { event: 'place_load_failed', project: selected?.id || '', tab: tabId || '', place, target_project: activeOnlineProject.id, connection: activeOnlineProject.connection, reason })
        setRemotePaneErrors(current => ({ ...current, [activeOnlineKey]: tunnelReason || reason || `Could not reach ${activeOnlineProject.name}.` }))
      })
    return () => { cancelled = true }
  }, [activeOnlineKey, activeOnlineProject?.id, activeOnlineProject?.connection, activeOnlineProject?.name, activeOnlineProject?.kind, product, remotePaneRetry, selected?.id, tabId])
  const lastPlaceLogRef = useRef('')
  useEffect(() => {
    if (!selected?.id || !tabId) return
    const targetProject = activeOnlineProject?.id || selected.id
    const connection = activeOnlineProject?.connection || ''
    const key = `${selected.id}|${tabId}|${activePlaceKind}|${targetProject}|${connection}`
    if (lastPlaceLogRef.current === key) return
    lastPlaceLogRef.current = key
    console.info('[CREW_PLACE]', { event: 'chat_place_selected', project: selected.id, tab: tabId, place: activePlaceKind, target_project: targetProject, connection })
  }, [selected?.id, tabId, activePlaceKind, activeOnlineProject?.id, activeOnlineProject?.connection])
  const paneProject = activeOnlineProject ? remotePaneSession : selected
  const panelProject = mainProjectPage ? selected : paneProject
  // A code path clicked in a reply, or a file picked in ⌘/Ctrl+K: Files opens it at the line. The server's file
  // search finds which repository a relative path belongs to; a path it cannot find says so instead of guessing.
  const filesFolder = paneProject ? paneProject.filesPath || paneProject.workspacePath : ''
  const currentCrewPath = paneProject?.workspacePath
  const currentCrewConnection = paneProject?.connectionId ?? activeOnlineProject?.connection
  useEffect(() => {
    if (!fileSearchAllowed || !filesFolder || !currentCrewPath) return
    const unregister = registerProjectFileOpener(filesFolder)
    let pending: AbortController | null = null
    const open = (event: Event) => {
      const request = (event as CustomEvent<OpenProjectFileRequest>).detail
      if (!request?.path) return
      pending?.abort()
      const controller = new AbortController(); pending = controller
      const identity = captureChatIdentity()
      const resolved = request.chatPath
        ? resolveChatFilePaths(currentCrewPath, currentCrewConnection, identity, [request.path], controller.signal)
          .then(files => files?.[request.path])
        : (request.exact ? Promise.resolve(request.path) : findProjectFile(filesFolder, request, controller.signal))
          .then(path => path ? { path, preview: false } : undefined)
      void resolved.then(async file => {
        if (controller.signal.aborted || !isChatIdentityCurrent(identity)) return
        if (!file) { useChatStore.getState().addToast('This file is no longer available.', 'error'); return }
        setWorkspaceViewTarget('files', file.preview
          ? `preview:${JSON.stringify({ path: file.path, sessionId: activeSessionId, workspacePath: currentCrewPath })}`
          : 'browse')
        setPanelOpen(true)
        selectWorkspaceView('files')
        if (!file.preview) {
          const workspace = useWorkspaceStore.getState()
          void workspace.scrollToFile(file.path)
          void workspace.highlightFile(file.path)
          await openWorkspaceFile(file.path, request.line)
        }
      })
        .catch(() => { if (!controller.signal.aborted && isChatIdentityCurrent(identity)) useChatStore.getState().addToast('Could not open this file.', 'error') })
    }
    window.addEventListener(OPEN_PROJECT_FILE_EVENT, open)
    return () => { unregister(); pending?.abort(); window.removeEventListener(OPEN_PROJECT_FILE_EVENT, open) }
  }, [fileSearchAllowed, filesFolder, currentCrewPath, currentCrewConnection, activeSessionId, selectWorkspaceView, setPanelOpen])
  const isShared = isWorkSessionRun(selected)
  const firstChatPending = isFirstChatPending({
    hasSelected: !!selected,
    projectReady,
    hasTab: !!tabId,
    hasTerminalConversation: !!terminalConversation,
    isSharedProject: Boolean(selected?.shared),
    isRunOnly: isShared,
    isProjectUser: projectUser,
  })
  // A Team member's own agents work in one place; in the other the Crew is one plain screen (owner, 5 Nov).
  const worksElsewhere = useCrewWorksElsewhere(product.profileId === 'work' ? selected?.id || '' : '', tabId).elsewhere
  const teamHubActive = Boolean(selected) && !isShared && workspaceView === 'mcp' && accessPageOpen
  useEffect(() => {
    if (!teamHubActive) setTeamHubChatOpen(false)
  }, [teamHubActive])
  const prevTeamHubTabId = useRef<string | null | undefined>(tabId)
  useEffect(() => {
    const prev = prevTeamHubTabId.current
    prevTeamHubTabId.current = tabId
    if (teamHubActive && !teamHubChatOpen && tabId && prev && tabId !== prev) {
      selectWorkspaceView('context', false)
    }
  }, [tabId, teamHubActive, teamHubChatOpen, selectWorkspaceView])
  useEffect(() => {
    if (terminalConversation && teamHubActive && !teamHubChatOpen) {
      selectWorkspaceView('context', false)
    }
  }, [terminalConversation, teamHubActive, teamHubChatOpen, selectWorkspaceView])
  useEffect(() => {
    if (!teamHubActive) return
    const reveal = () => { setTeamHubChatOpen(true); openChatPane() }
    window.addEventListener('agentworks:reveal-chat', reveal)
    return () => window.removeEventListener('agentworks:reveal-chat', reveal)
  }, [teamHubActive, openChatPane])
  // The owner reaching their Mac Crew through the server gets its chat alone; the server says so (crew_owner_on_mac.go).
  // When viewing an online 24/7 (or SSH) chat tab inside that Mac project, do not apply the Mac-only banner or hide the
  // online project's files pane (#8958, #8392).
  const activeChatRunsOnline = Boolean(activeOnlineProject && activeOnlineProject.kind !== 'mac')
  const projectChatOnly = useCrewChatOnly(product.profileId === 'work' ? selected?.id : undefined)
  const chatOnly = projectChatOnly && !activeChatRunsOnline
  const panelHidden = chatOnly
  const canLinkChatFiles = fileSearchAllowed && !chatOnly && !teammateIdentity
  const chatFileScope = useMemo(() => canLinkChatFiles && currentCrewPath ? {
    lookup: createChatFileLookup(currentCrewPath, currentCrewConnection),
    open: (ref: Parameters<typeof requestOpenProjectFile>[0]) => requestOpenProjectFile(ref, false, true),
  } : null, [canLinkChatFiles, currentCrewPath, currentCrewConnection])

  const projectChatOnlyLine = useCrewChatOnlyLine(product.profileId === 'work' && (projectChatOnly || projectUser) ? selected?.id : undefined)
  const chatOnlyLine = activeChatRunsOnline ? undefined : projectChatOnlyLine
  const { private: chatPrivateLine } = useChatShareLines(tabId)
  const sharedPanels = SHARED_CREW_WORKSPACE_PANELS
  const workspacePanels = useMemo(() => isShared ? sharedPanels : projectUser ? PROJECT_USER_WORKSPACE_PANELS : enabledWorkspacePanels, [enabledWorkspacePanels, isShared, projectUser, sharedPanels])
  useEffect(() => {
    const open = (event: Event) => {
      const session = (event as CustomEvent<{ sessionId: string }>).detail?.sessionId
      if (session !== activeSessionId || !session || isShared || !isWorkWorkspaceViewEnabled('files', workspacePanels)) return
      selectWorkspaceView('files')
    }
    window.addEventListener(chatFilesNavigationEvent, open)
    return () => window.removeEventListener(chatFilesNavigationEvent, open)
  }, [activeSessionId, isShared, workspacePanels, selectWorkspaceView])
  // The chat box chip opens this chat's Context section in the right pane (the project menu view holds it).
  useEffect(() => {
    const open = (event: Event) => {
      const session = (event as CustomEvent<{ sessionId: string }>).detail?.sessionId
      if (session !== activeSessionId || !session || isShared) return
      setPanelOpen(true)
      selectWorkspaceView('context')
    }
    window.addEventListener(openChatContextPanelEvent, open)
    return () => window.removeEventListener(openChatContextPanelEvent, open)
  }, [activeSessionId, isShared, setPanelOpen, selectWorkspaceView])
  const openWorkPresentationView = useCallback((view: string, target?: string) => {
    if (!(view in WORK_UI_PRESENTATION_VIEWS)) return
    const panel = WORK_UI_PRESENTATION_VIEWS[view as WorkUIPresentationView]
    if (!isWorkWorkspaceViewEnabled(panel, workspacePanels)) return
    if (isWorkSessionRun(selected) && !sharedPanels.has(panel)) return
    if (projectUser && !PROJECT_USER_WORKSPACE_PANELS.has(panel)) return
    if (panel === 'schedules') {
      const automationTarget = target === 'webhooks' ? 'triggers' : target || 'schedules'
      setWorkspaceViewTarget('workshop', automationTarget)
    }
    if (panel === 'memory' && target) setWorkspaceViewTarget('memory', target)
    if (panel === 'mcp' && target) {
      setWorkspaceViewTarget('mcp', target)
    }
    setPanelOpen(true)
    selectWorkspaceView(panel)
  }, [projectUser, selected?.shared, selectWorkspaceView, sharedPanels, showShell, workspacePanels])
  useEffect(() => {
    if (product.profileId === 'work' && pendingWorkflowRun?.crewId === selected?.id) openWorkPresentationView('workflow')
  }, [pendingWorkflowRun, selected?.id, product.profileId, openWorkPresentationView])
  useEffect(() => listenForProjectIntegrationNavigation(() => {
    if (projectUser) return
    setPanelOpen(true)
    selectWorkspaceView('mcp')
  }), [projectUser, selectWorkspaceView])
  // Opt-in `#brain/<owner>/<repo>[/<path>]` chat citations open this project's right Brain panel (#9031).
  const brainCitationProjectId = panelProject?.id || selected?.id
  const canOpenBrainCitations = Boolean(brainCitationProjectId && !isShared && !projectUser && isWorkWorkspaceViewEnabled('mcp', workspacePanels))
  useEffect(() => {
    if (!canOpenBrainCitations || !brainCitationProjectId) return
    const unregister = registerBrainCitationOpener(brainCitationProjectId)
    const open = (event: Event) => {
      const detail = (event as CustomEvent<OpenBrainCitationDetail>).detail
      if (!detail || detail.projectId !== brainCitationProjectId) return
      if (!validateBrainCitationTarget({ repo: detail.repo, path: detail.path })) return
      openWorkPresentationView('mcp', 'brain')
    }
    window.addEventListener(OPEN_BRAIN_CITATION_EVENT, open)
    return () => {
      window.removeEventListener(OPEN_BRAIN_CITATION_EVENT, open)
      unregister()
    }
  }, [canOpenBrainCitations, brainCitationProjectId, openWorkPresentationView])
  useEffect(() => {
    const open = (event: Event) => {
      const detail = (event as CustomEvent<{ projectId?: string }>).detail
      if (detail?.projectId !== selected?.id || isShared || projectUser) return
      // A server project opened in the Mac app keeps its folders on this Mac in Integrations (owner, 27 Nov).
      if (isLocalDeployment() && remoteProjectConnection(selected?.id) && isWorkWorkspaceViewEnabled('mcp', workspacePanels)) {
        setPanelOpen(true)
        setWorkspaceViewTarget('mcp', 'mac-folders')
        selectWorkspaceView('mcp')
        return
      }
      if (!isWorkWorkspaceViewEnabled('identity', workspacePanels)) return
      setWorkspaceViewTarget('identity', 'location')
      selectWorkspaceView('identity')
    }
    window.addEventListener('agentworks:open-chat-laptop', open)
    return () => window.removeEventListener('agentworks:open-chat-laptop', open)
  }, [selected?.id, isShared, workspacePanels, selectWorkspaceView, setPanelOpen])
  useEffect(() => {
    const open = (event: Event) => {
      const detail = (event as CustomEvent<{ projectId?: string }>).detail
      if (detail?.projectId !== selected?.id || !isWorkWorkspaceViewEnabled('costs', workspacePanels)) return
      selectWorkspaceView('costs')
    }
    window.addEventListener('agentworks:open-chat-usage', open)
    return () => window.removeEventListener('agentworks:open-chat-usage', open)
  }, [selected?.id, workspacePanels, selectWorkspaceView])
  // The chat mode menu's "Manage folders" opens Integrations › Folders on this Mac in this project's side panel.
  useEffect(() => {
    const open = (event: Event) => {
      if ((event as CustomEvent<{ projectId?: string }>).detail?.projectId !== selected?.id || isShared || !isWorkWorkspaceViewEnabled('mcp', workspacePanels)) return
      setWorkspaceViewTarget('mcp', event.type === 'agentworks:open-team-linked-projects' ? 'linked-projects' : 'mac-folders')
      setPanelOpen(true)
      selectWorkspaceView('mcp')
    }
    window.addEventListener(openCrewMacFoldersEvent, open)
    window.addEventListener('agentworks:open-team-linked-projects', open)
    return () => {
      window.removeEventListener(openCrewMacFoldersEvent, open)
      window.removeEventListener('agentworks:open-team-linked-projects', open)
    }
  }, [selected?.id, isShared, workspacePanels, setPanelOpen, selectWorkspaceView])
  // openCrewAccess (an agent's "Sharing…", the side panel's Access lines) open the one Access page, the
  // same workspace pane in the Mac app and on the website; it then opens the asked tab (and scrolls to Sync).
  useEffect(() => {
    const open = (event: Event) => {
      if ((event as CustomEvent<{ projectId?: string }>).detail?.projectId !== selected?.id || isShared) return
      if ((event as CustomEvent).detail.section === 'team') setChatOpen(true)
      if ((event as CustomEvent).detail.teamSection === 'onboarding') {
        setPanelOpen(true)
        selectWorkspaceView('context')
        return
      }
      setWorkspaceViewTarget('mcp', 'access')
      setPanelOpen(true)
      selectWorkspaceView('mcp')
    }
    window.addEventListener('agentworks:open-crew-access', open)
    return () => window.removeEventListener('agentworks:open-crew-access', open)
  }, [selected?.id, isShared, selectWorkspaceView])
  useEffect(() => {
    // Team pins are shortcuts to the same menu, including when restored on startup.
    if (!selected || isShared || sidebarToolTab?.kind !== 'page') return
    const page = sidebarToolTab.page
    if (page !== 'team') return
    closeSidebarToolTab()
    openCrewAccess(selected.id, '', 'team')
  }, [selected?.id, isShared, sidebarToolTab])
  useEffect(() => {
    const open = (event: Event) => {
      const detail = (event as CustomEvent<{ projectId?: string; folder?: string }>).detail
      if (!detail || detail.projectId !== selected?.id || isShared) return
      const clean = (detail.folder || '').trim().replace(/^\/+|\/+$/g, '')
      setWorkspaceViewTarget('files', clean ? `folder:${encodeURIComponent(clean)}` : 'browse')
      setPanelOpen(true)
      selectWorkspaceView('files')
    }
    window.addEventListener('agentworks:open-crew-folder', open)
    return () => window.removeEventListener('agentworks:open-crew-folder', open)
  }, [selected?.id, isShared, selectWorkspaceView])
  const openProjectSettings = useCallback(() => {
    if (!selected || isShared || !isWorkWorkspaceViewEnabled('identity', workspacePanels)) {
      useChatStore.getState().addToast('Settings isn’t available in this project.', 'error')
      return
    }
    window.dispatchEvent(new Event('close-app-sidebar'))
    setCreateOpen(false)
    setWorkspaceViewTarget('identity', 'general')
    setPanelOpen(true)
    selectWorkspaceView('identity')
  }, [selected, isShared, workspacePanels, setPanelOpen, selectWorkspaceView])
  const openProjectDeleteDialog = useCallback(() => {
    if (!selected || isShared || selected.shared || !product.hasIdentity) {
      useChatStore.getState().addToast('Only the project owner can delete this project.', 'error')
      return
    }
    window.dispatchEvent(new Event('close-app-sidebar'))
    setCreateOpen(false)
    setDeleteError(null)
    setDeleteCandidate(selected)
  }, [selected, isShared, product.hasIdentity])
  const sidebarProjectAction = useSidebarProjectAction(state => state.request)
  useEffect(() => {
    if (!sidebarProjectAction || product.profileId !== 'work' || sidebarProjectAction.projectId !== selected?.id) return
    if (sidebarProjectAction.action !== 'settings' && sidebarProjectAction.action !== 'delete') return
    if (!takeSidebarProjectAction(sidebarProjectAction)) return
    if (sidebarProjectAction.action === 'settings') openProjectSettings()
    else openProjectDeleteDialog()
  }, [sidebarProjectAction, product.profileId, selected?.id, openProjectSettings, openProjectDeleteDialog])
  useEffect(() => {
    if (product.profileId !== 'work') return
    const onSettings = (event: Event) => {
      if ((event as CustomEvent<{ projectId?: string }>).detail?.projectId !== selected?.id) return
      openProjectSettings()
    }
    const onDelete = (event: Event) => {
      if ((event as CustomEvent<{ projectId?: string }>).detail?.projectId !== selected?.id) return
      openProjectDeleteDialog()
    }
    window.addEventListener('crew-project-settings', onSettings)
    window.addEventListener('crew-project-delete', onDelete)
    return () => {
      window.removeEventListener('crew-project-settings', onSettings)
      window.removeEventListener('crew-project-delete', onDelete)
    }
  }, [product.profileId, selected?.id, openProjectSettings, openProjectDeleteDialog])
  useEffect(() => {
    if (!pendingWorkView) return
    if (pendingWorkView === 'triggers' || pendingWorkView === 'conditions') {
      if (selected?.id !== selectedProjectIdFor(product)) return
      openWorkPresentationView('schedules', pendingWorkView)
    } else {
      openWorkPresentationView(pendingWorkView)
    }
    setPendingWorkView(null)
  }, [openWorkPresentationView, pendingWorkView, product, selected?.id, setPendingWorkView])
  const workUIAdapter = useMemo<WorkspaceUIControlAdapter>(() => ({
    getView: () => workPresentationView(workspaceView),
    openView: openWorkPresentationView,
    refreshView: () => setWorkspaceViewRefresh(value => value + 1),
    isViewSupported: (view) => view in WORK_UI_PRESENTATION_VIEWS &&
      isWorkWorkspaceViewEnabled(WORK_UI_PRESENTATION_VIEWS[view as WorkUIPresentationView], workspacePanels),
    labelForView: (view) => WORK_UI_LABELS[view as WorkUIPresentationView] ?? view,
    actorLabel: product.noun,
    getTarget: (view, host) => view === 'mcp' || view === 'memory' ? host?.querySelector<HTMLElement>('[data-ui-view-section]')?.dataset.uiViewSection : view === 'workshop' || view === 'schedules' ? useWorkspaceViewTargetStore.getState().workspaceViewTarget?.target : undefined,
  }), [openWorkPresentationView, product.noun, workspaceView, workspacePanels])
  useWorkspaceUIControl(activeSessionId ?? undefined, workUIAdapter)

  useEffect(() => {
    const session = activeSessionId ?? undefined
    if (handledLegacyViewEvents.current.session !== session) {
      handledLegacyViewEvents.current = { session, count: legacyViewEvents.length, since: Date.now() }
      return
    }
    for (const event of legacyViewEvents.slice(handledLegacyViewEvents.current.count)) {
      // The chat's history loads after it opens; an old "open the dashboard" must not
      // replay (it took phones straight to the dashboard). A minute covers clock skew.
      if (event.at && event.at < handledLegacyViewEvents.current.since - 60_000) continue
      const view = event.payload.view
      if (typeof view === 'string') {
        openWorkPresentationView(view)
        if (event.payload.action === 'refresh') setWorkspaceViewRefresh(value => value + 1)
      }
    }
    handledLegacyViewEvents.current = { ...handledLegacyViewEvents.current, session, count: legacyViewEvents.length }
  }, [activeSessionId, legacyViewEvents, openWorkPresentationView])


  // Keep the workspace's inputs stable while chat state changes. The pane is
  // memoized, and each callback only changes when its project or action changes.
  const workspaceProjectId = selected?.id
  // Stable, so the memoized workspace pane never re-renders because of it.
  const sharedWorkspaceOwner = useMemo(() => isWorkSessionRun(selected) && selected?.shared
    ? { ownerId: selected.shared.ownerId, ownerUsername: selected.shared.ownerUsername }
    : undefined, [selected?.shared])
  const changeNativeAgentTools = useCallback(async (enabled: boolean) => {
    await updateNativeAgentTools(workspaceProjectId!, enabled)
    markWorkProjectRuntimeDirty(workspaceProjectId!)
  }, [workspaceProjectId, updateNativeAgentTools])
  const changeDeveloperTools = useCallback(async (mode: DeveloperToolsMode) => {
    await updateDeveloperTools(workspaceProjectId!, mode)
  }, [workspaceProjectId, updateDeveloperTools])
  const changeSelectedServers = useCallback((servers: string[]) => updateSelections(workspaceProjectId!, { selectedServers: servers }), [workspaceProjectId, updateSelections])
  const changeSelectedSkills = useCallback((skills: string[]) => updateSelections(workspaceProjectId!, { selectedSkills: skills }), [workspaceProjectId, updateSelections])
  const changeSelectedGlobalSecrets = useCallback((secrets: string[]) => updateSelections(workspaceProjectId!, { selectedGlobalSecrets: secrets }), [workspaceProjectId, updateSelections])
  const changeProjectIdentity = useCallback((patch: ProductIdentityPatch) => updateIdentity(workspaceProjectId!, patch), [workspaceProjectId, updateIdentity])

  useEffect(() => {
    useModeStore.getState().setModeCategory('multi-agent')
    useAppStore.getState().setAgentMode('multi-agent')
  }, [])

  useEffect(() => {
    let cancelled = false
    const load = async () => {
      const panels = await loadAgentProfileUIPanels(product.profileId, product.profileVersion)
      if (selected?.id) {
        try {
          const { data } = await api.post<{ ui_panels?: string[] }>('/api/workspaces', { action: 'get', workspace_id: `${product.profileId}:${selected.id}` })
          if (data.ui_panels?.length) { if (!cancelled) setEnabledWorkspacePanels(new Set(data.ui_panels)); return }
        } catch { /* Older servers keep their profile-declared panels. */ }
      }
      if (!cancelled) setEnabledWorkspacePanels(panels.size > 0 ? panels : undefined)
    }
    const settingsChanged = () => { markWorkProjectRuntimeDirty(selected?.id || ''); void load() }
    void load()
    window.addEventListener('agentworks:project-settings-changed', settingsChanged)
    return () => { cancelled = true; window.removeEventListener('agentworks:project-settings-changed', settingsChanged) }
  }, [product, selected?.id])

  // Capture the deep link's view on first render, before the URL projection
  // or any later effect can rewrite the address bar and hide it. On a browser
  // refresh (Cmd+R), ignore any stale URL sub-view so we always land on the
  // Project Menu (#5892).
  const initialRouteView = useRef<{ id: string; view: WorkWorkspaceView; target?: string } | null | undefined>(undefined)
  if (initialRouteView.current === undefined) {
    if (pageReloadRef.current) {
      initialRouteView.current = null
    } else {
      const route = currentProductRoute()
      const view = route?.surface === product.profileId && route.id ? normalizeWorkWorkspaceView(route.view) : null
      const target = ({ share: 'share', slack: isLocalDeployment() ? 'slack-account' : 'slack-bot', dashboards: 'dashboards' } as Record<string, string>)[route?.view ?? '']
      initialRouteView.current = view && route?.id && !(view === 'mcp' && !target) ? { id: route.id, view, target } : null
    }
  }
  const routeSuppliedView = selected && !pageReloadRef.current
    ? (initialRouteView.current?.id === selected.id ? initialRouteView.current.view : (() => {
        const next = routeView(product.profileId, selected.id, normalizeWorkWorkspaceView, product.defaultView)
        return next === 'mcp' ? null : next
      })())
    : null

  // If the user refreshed an older URL that still carried a sub-view (e.g. /projects/<id>/mcp),
  // clean the address bar back to the project + agent route on mount, then clear the reload flag (#5892).
  useEffect(() => {
    if (!pageReloadRef.current || !selected) return
    const route = currentProductRoute()
    if (route?.surface === product.profileId && route.id === selected.id && route.view) {
      const cleanPath = productRoutePath({ surface: product.profileId, id: selected.id, agent: selectedAgent })
      if (cleanPath !== window.location.pathname + window.location.search) {
        window.history.replaceState({}, '', cleanPath)
      }
    }
    pageReloadRef.current = false
  }, [product.profileId, selected?.id, selectedAgent])

  // Explicit panel deep links win over the theme's starting layout. A manual
  // toggle/restored workspace choice likewise survives later theme refreshes.
  useEffect(() => {
    if (routeSuppliedView && routeSuppliedView !== 'context') setPanelOpen(true)
  }, [routeSuppliedView, setPanelOpen])

  useLayoutEffect(() => {
    const initialRoute = initialRouteView.current
    const matchingRoute = initialRoute && initialRoute.id === selected?.id ? initialRoute : null
    const nextView = resolveWorkInitialView({
      routeLink: routeSuppliedView ? { view: routeSuppliedView, target: matchingRoute?.target } : null,
      defaultView: product.defaultView,
      isRunMode: isWorkSessionRun(selected),
      reload: Boolean(pageReloadRef.current),
    })
    // The captured link view is spent once applied (and is keyed to its
    // project), so switching projects never reapplies an old ?view.
    if (matchingRoute) {
      if (matchingRoute.target) setWorkspaceViewTarget('mcp', matchingRoute.target)
      initialRouteView.current = null
    }
    setWorkspaceView(nextView)
    const nextRatio = readWorkSplitRatio(selected?.id)
    splitRatioRef.current = nextRatio
    setSplitRatioState(nextRatio)
    setMobilePane(routeSuppliedView && routeSuppliedView !== 'context' ? 'workspace' : 'chat')
  }, [product.defaultView, product.profileId, selected?.id, selected?.shared, selected?.workspacePath])

  useWorkspaceReturn(product.profileId, selected?.id, selected ? workspaceView : undefined,
    { chat_open: chatOpen, panel_open: panelOpen, split_ratio: splitRatio, navigation_mode: 'fixed' },
    saved => {
      setChatOpen(isMobile || saved.chat_open); setPanelOpen(saved.panel_open)
      splitRatioRef.current = saved.split_ratio; setSplitRatioState(saved.split_ratio); writeWorkSplitRatio(selected?.id, saved.split_ratio)
    },
  )

  // Every panel starts beside chat. Manual expansion lasts until the next page.
  const previousPanelLocation = useRef<string | null>(null)
  useEffect(() => {
    const location = `${selected?.id ?? ''}:${workspaceView}`
    if (previousPanelLocation.current === location) return
    previousPanelLocation.current = location
    setChatOpen(true)
  }, [selected?.id, workspaceView])

  useEffect(() => {
    if (isWorkSessionRun(selected)) {
      // Identity is always "enabled", so shared Crews need their own
      // fallback: a stale saved view must land on the inspect surface.
      if (!SHARED_CREW_WORKSPACE_PANELS.has(workspaceView)) selectWorkspaceView('dashboard', false)
      return
    }
    if (projectUser) {
      if (!PROJECT_USER_WORKSPACE_PANELS.has(workspaceView)) selectWorkspaceView('context', false)
      return
    }
    // Keep a route-supplied view only while it is enabled for this product
    // and person; a link to a disabled view still falls back below.
    if (routeSuppliedView && workspaceView === routeSuppliedView && isWorkWorkspaceViewEnabled(routeSuppliedView, enabledWorkspacePanels)) return
    if (!isWorkWorkspaceViewEnabled(workspaceView, enabledWorkspacePanels)) {
      setWorkspaceView(product.defaultView)
    }
  }, [enabledWorkspacePanels, product.defaultView, product.profileId, projectUser, selectWorkspaceView, selected?.id, selected?.shared, showShell, workspaceView, routeSuppliedView])

  const setSplitRatio = useCallback((next: number, persist = false) => {
    const width = splitLayoutRef.current?.getBoundingClientRect().width || window.innerWidth
    const ratio = clampWorkSplitRatio(next, width)
    splitRatioRef.current = ratio
    setSplitRatioState(ratio)
    if (persist) writeWorkSplitRatio(selected?.id, ratio)
  }, [selected?.id])
  // The dashboard pane is sized by dragging its edge (owner, 8 Dec), like the other side panes; no layout menu.
  const startDashboardPaneResize = useCallback((event: React.PointerEvent<HTMLDivElement>) => {
    const container = splitLayoutRef.current
    if (!container) return
    event.preventDefault()
    const rect = container.getBoundingClientRect()
    const onMove = (moveEvent: PointerEvent) => setSplitRatio((moveEvent.clientX - rect.left) / Math.max(rect.width, 1))
    const onUp = () => {
      setSplitRatio(splitRatioRef.current, true)
      window.removeEventListener('pointermove', onMove)
      window.removeEventListener('pointerup', onUp)
      window.removeEventListener('pointercancel', onUp)
    }
    window.addEventListener('pointermove', onMove)
    window.addEventListener('pointerup', onUp)
    window.addEventListener('pointercancel', onUp)
  }, [setSplitRatio])
  const resetDashboardPaneWidth = useCallback(() => setSplitRatio(0.5, true), [setSplitRatio])

  const createProject = useCallback(async (title: string, description: string, icon?: string, runsOn?: RunsOnSelection, onboarding?: CrewOnboarding, rootPath?: string, localChats?: { chats: LocalChat[]; claudeDir?: string; schedules?: MacSchedule[] }, firstMessage?: string, connection?: string, setupIds?: string[], newFolder?: boolean, whoWorksHere?: WhoWorksHere) => {
    if (creating) return
    const user = useAuthStore.getState().user
    const server = useWorkspaceConnectionStore.getState().activeWorkspaceId
    if (!hasProductCreateAccess(user, useAuthStore.getState().isMultiUserMode, product.profileId)) return
    const isCurrent = () => useAuthStore.getState().user?.id === user?.id && useWorkspaceConnectionStore.getState().activeWorkspaceId === server
    setCreating(true)
    setCreateError(null)
    try {
      const created = await create(title, description, icon, runsOn, rootPath, firstMessage, connection, newFolder, whoWorksHere)
      if (!isCurrent()) return
      const pinScope = connectedWorkHistoryScope()
      if (pinScope && product.profileId === 'work' && !created.existing) {
        const pinConnection = created.connectionId || connection || getRawActiveWorkspaceId()
        setJustPinnedProject({ projectId: created.id, scope: pinScope, key: connectedProjectKey(pinConnection, 'crew', created.id) })
      }
      if (created.creationWarnings?.length) useChatStore.getState().addToast(created.creationWarnings.join(' '), 'warning')
      // Bring in the folder's setup (#6160) and its chosen chats (#7241): the new project gets them, and its page
      // shows what came in. A chat that can't be copied leaves the project as it is, rather than a failed Create.
      let imported: ImportedLocalChat | undefined
      const results: FolderSetupResult[] = []
      if ((setupIds?.length || localChats?.schedules?.length) && rootPath) {
        try {
          results.push(...await importFolderSetup(created.id, setupIds || [], undefined, connection, localChats?.schedules))
          if (!isCurrent()) return
        } catch {
          if (!isCurrent()) return
          useChatStore.getState().addToast('Your project is ready, but its folder setup could not be brought in. Try again from the project’s start page.', 'warning')
        }
      }
      if (localChats?.chats.length && rootPath) {
        const done = await importFolderChats(localChats.chats, { project_id: created.id, ...(localChats.claudeDir ? { claude_dir: localChats.claudeDir } : {}) }, connection)
        if (!isCurrent()) return
        results.push(...done.results)
        imported = done.imported[0]
      }
      if (rootPath && !newFolder && !connection && !created.connectionId && !created.existing && product.profileId === 'work') {
        setPluginSetup({ workspace: created.workspacePath, current: isCurrent })
      }
      if (results.length) setSetupDone({ projectId: created.id, results })
      if (onboarding) {
        const next = await prepareCrewOnboarding({
          scope: projectMenuHistoryScope(server || 'local', user?.id || 'pending', product.profileId, created.id),
          onboarding, isCurrent,
        })
        if (next === 'stale') return
        setPanelOpen(true)
        if (!imported) {
          setWorkspaceView('context')
        }
      }
      setCreateOpen(false)
      // The start page's first message (#4439) opens the project's first chat and is sent there.
      if (firstMessage && !imported) {
        if (created.existing) setProjectRequest({ projectId: created.id, kind: 'start', firstMessage, destination: created.connectionId || connection || getRawActiveWorkspaceId() })
        else { pendingSend.current = firstMessage; setProjectRequest({ projectId: created.id, kind: 'start' }) }
      }
      if (imported) {
        openAppProduct({ surface: 'work', id: created.id, agent: imported.conversation_key.split(':chat:')[1] })
        // The project's agent strip listed its chats before the import finished: list again now so the imported chat
        // opens at once instead of at the strip's next 15 s refresh (owner, 8 Dec: "took some time but there is no loading").
        window.dispatchEvent(new CustomEvent('crew-agents-refresh', { detail: { projectId: created.id } }))
        // A new tab loads saved messages only on page load: show the imported history now, as importing inside a
        // project does (owner, 8 Dec: a chat imported with a new project showed only the next message).
        void hydrateTabEvents(imported.session_id, { workspacePath: created.workspacePath, preferChatHistory: true, fallbackToChatHistory: true })
          .catch(err => console.error('[LOCAL_PROJECT] imported chat history load failed', err))
      }
    } catch (cause) {
      const errorText = localFileError(cause)
      console.warn('[CREW_PROJECT]', { event: 'create_failed', connection: connection || 'local', error: errorText })
      reportClientEvent('project_created', { detail: connection ? 'remote_failed' : 'local_failed' })
      setCreateError(errorText)
    } finally {
      setCreating(false)
    }
  }, [create, creating, product.itemNoun, product.profileId])

  const canCreateProjects = useAuthStore(state => hasProductCreateAccess(state.user, state.isMultiUserMode, product.profileId))
  const refuseCreate = useCallback(() => {
    useCommandDialogStore.getState().setNewProjectOpen(false)
    useChatStore.getState().addToast(`Your account cannot create a ${product.itemNoun}. Ask an administrator to allow it.`, 'info')
  }, [product.itemNoun])
  const openCreateProject = useCallback(() => {
    if (!canCreateProjects) {
      refuseCreate()
      return
    }
    setCreateError(null)
    clearProjectRequest()
    setCreateOpen(true)
  }, [canCreateProjects, refuseCreate])
  useProductCreateRequest('work', openCreateProject)

  const deleteProject = useCallback(async ({ deleteFolder, info }: { deleteFolder: boolean; info: DeleteProjectInfo | null }) => {
    if (!deleteCandidate || deletingProjectId) return
    setDeletingProjectId(deleteCandidate.id)
    setDeleteError(null)
    try {
      const result = await remove(deleteCandidate.id, deleteCandidate.product, { deleteFolder })
      const title = deleteCandidate.title
      const folderPath = info?.folder_path
      setDeleteCandidate(null)
      if (result.folderDeleteError) {
        useChatStore.getState().addToast(
          `Removed ${product.noun} “${title}” from AgentWorks, but could not remove its folder: ${result.folderDeleteError}`,
          'warning',
        )
      } else if (info?.folder_backed) {
        if (deleteFolder && result.folderDeleted) {
          useChatStore.getState().addToast(
            result.folderTrashed
              ? `Deleted ${product.noun} “${title}” and moved ${folderPath || 'its folder'} to Trash.`
              : `Deleted ${product.noun} “${title}” and its folder.`,
            'success',
          )
        } else {
          useChatStore.getState().addToast(
            folderPath
              ? `Removed ${product.noun} “${title}” from AgentWorks. Your files at ${folderPath} were kept.`
              : `Removed ${product.noun} “${title}” from AgentWorks. Your files were kept.`,
            'success',
          )
        }
      } else {
        useChatStore.getState().addToast(`Deleted ${product.noun} “${title}” and its server files.`, 'success')
      }
    } catch (cause) {
      const detail = (cause as { response?: { data?: { error?: string | { message?: string } } } })?.response?.data?.error
      const serverMessage = typeof detail === 'string' ? detail : detail?.message
      const message = serverMessage || (cause instanceof Error ? cause.message : `Could not delete ${product.noun}.`)
      setDeleteError(message)
      useChatStore.getState().addToast(`Failed to delete ${product.noun}: ${message}`, 'error')
    } finally {
      setDeletingProjectId(null)
    }
  }, [deleteCandidate, deletingProjectId, product.noun, remove])

  const stopDeleteCandidateTurn = useCallback(async (target: WorkSession) => {
    try {
      await agentApi.stopSession(target.sessionId, true)
    } catch (cause) {
      const status = (cause as { response?: { status?: number } })?.response?.status
      if (status !== 404) throw cause
    }
  }, [])

  const deleteCandidateConnectionId = deleteCandidate?.connectionId || (deleteCandidate ? remoteProjectConnection(deleteCandidate.id) : undefined)
  const deleteCandidateConnection = deleteCandidateConnectionId
    ? connections.find(item => item.id === deleteCandidateConnectionId)
    : undefined
  const deletePlaceKind: DeleteProjectPlaceKind = deleteCandidateConnection
    ? (deleteCandidateConnection.kind === 'ssh' ? 'ssh' : 'online')
    : (startCanChooseFolder ? 'mac' : 'online')
  const deletePlaceLabel = deleteCandidateConnection
    ? (deleteCandidateConnection.kind === 'ssh' ? `${deleteCandidateConnection.name} (SSH)` : deleteCandidateConnection.name)
    : (startCanChooseFolder ? 'This Mac' : startPlace)

  const topBarControl = useMemo(() => (
    <WorkTopBarControl
      product={product}
      sessions={sessions}
      selected={selected}
      onSelect={session => {
        if (session.product === product.profileId) { select(session.id); return }
        const navigation = useProductSurfaceStore.getState()
        navigation.setSelectedWorkProjectId(session.id)
        navigation.setProductSurface(session.product)
      }}
      onNewProject={openCreateProject}
      canCreate={canCreateProjects}
      creating={creating}
    />
  ), [canCreateProjects, creating, openCreateProject, product, select, selected, sessions])

  const tabSelection = useMemo(
    () => ({ projectId: selected?.id ?? '', tabId: tabId ?? '' }),
    [selected?.id, tabId],
  )
  const deferredTabSelection = useDeferredValue(tabSelection)
  // Defer same-project tab switches for heavy panes (ChatArea + right-pane
  // WorkWorkspacePane) so discrete sidebar clicks flush only the urgent
  // sidebar highlight and header synchronously before paint; cross-project
  // switches stay synchronous so project context and tabId never mix (#8300).
  const deferredChatTabId = (
    deferredTabSelection.projectId === (selected?.id ?? '') && deferredTabSelection.tabId && tabId
      ? deferredTabSelection.tabId
      : tabId
  )
  const canImportChatOnEmpty = Boolean(
    selected && importAvailability?.projectId === selected.id && (importAvailability.chats || !!importAvailability.otherChats),
  )
  const chatEmptyLandingContent = useMemo(
    () => (selected && deferredChatTabId
      ? <ChatEmptyState tabId={deferredChatTabId} projectName={selected.title} canImportChat={canImportChatOnEmpty} />
      : undefined),
    [selected, deferredChatTabId, canImportChatOnEmpty],
  )
  const workspacePropsWorkspacePath = paneProject?.workspacePath ?? selected?.workspacePath
  const workspacePropsView = workPresentationView(workspaceView)
  const workspacePaneProps = useMemo(
    () => ({
      'data-tour': 'crew-workspace',
      'data-ui-workspace': workspacePropsWorkspacePath,
      'data-ui-view': workspacePropsView,
    }) as React.HTMLAttributes<HTMLElement>,
    [workspacePropsWorkspacePath, workspacePropsView],
  )
  const chatPaneProps = useMemo(
    () => ({ 'data-tour': 'crew-chat' } as React.HTMLAttributes<HTMLElement>),
    [],
  )

  const error = sessionsError || chatError

  return (
    <ProjectProductProvider value={product}>
    <DeveloperModeContext.Provider value={developerToolsActive}>
    <div className="flex h-full min-h-0 bg-background">
      <UpdateProgressToast />
      <GlobalHumanFeedbackPrompt />
      <WorkProjectConfigEventWatcher
        tabId={tabId}
        profileId={product.profileId}
        refreshInteractionKinds={projectRefreshInteractionKinds}
        onRefresh={refresh}
      />
      <PerfProfiler id="left_menu">
        <ModePresetBar
          productControl={topBarControl}
          reduced
          activityMonitorInWorkspace={Boolean(selected) && !showProviders && !showSchedulesOverview && !adminPage}
        />
      </PerfProfiler>
      {pluginSetup?.current() && <PluginOnboarding key={pluginSetup.workspace} workspace={pluginSetup.workspace} close={() => setPluginSetup(null)} />}
      <DeleteProjectDialog
        project={deleteCandidate}
        noun={product.noun}
        hasIdentity={product.hasIdentity}
        placeLabel={deletePlaceLabel}
        placeKind={deletePlaceKind}
        isDeleting={deletingProjectId !== null}
        error={deleteError}
        onClearError={() => setDeleteError(null)}
        onClose={() => { if (!deletingProjectId) { setDeleteCandidate(null); setDeleteError(null) } }}
        onConfirm={options => { void deleteProject(options) }}
        onStopActiveTurn={stopDeleteCandidateTurn}
      />
      <div
        data-ui-workspace={selected?.workspacePath}
        data-ui-view={selected ? workPresentationView(workspaceView) : undefined}
        className="relative min-h-0 min-w-0 flex-1 overflow-hidden"
      >
        <LlmModalHost />
        {showSchedulesOverview && !showProviders && <SchedulesPage />}
        {adminPage && !showProviders && <AdminPages />}
        <div className={showProviders || showSchedulesOverview || adminPage ? 'hidden' : 'h-full'}>
          {createOpen ? (
            // New project (#4439): no dialog, just the message box; the first message creates the project.
            <div className="flex h-full flex-col">
              <div className="flex h-11 shrink-0 items-center gap-2 border-b border-border px-4 text-sm font-semibold">New
                {selected && <button type="button" disabled={creating} onClick={() => setCreateOpen(false)} className="ml-auto rounded-md px-2 py-1 text-xs font-normal text-muted-foreground hover:bg-muted hover:text-foreground">Cancel</button>}
              </div>
              <div className="min-h-0 flex-1">
                <StartPage mode="new" place={startPlace} canChooseFolder={startCanChooseFolder} submitting={creating} error={createError}
                  servers={startServers} projects={startProjects} defaultProjectId={selected?.id}
                  onImportDone={(projectId, connectionId) => {
                    if (projectId) {
                      setCreateOpen(false)
                      openProjectInPlace(connectionId || getRawActiveWorkspaceId(), { surface: 'work', id: projectId }, 'import_claude')
                    }
                  }}
                  onThread={(text, project, runsOn) => {
                    setCreateError(null)
                    setProjectRequest({ projectId: project.id, kind: 'start', firstMessage: text, destination: project.connection || getRawActiveWorkspaceId(), runsOn })
                    setCreateOpen(false)
                    openProjectInPlace(project.connection || getRawActiveWorkspaceId(), { surface: 'work', id: project.id }, 'new_thread')
                  }}
                  onSend={(text: string, folder: StartFolder, server?: StartServer, runsOn?: RunsOnSelection, newFolder?: boolean, whoWorksHere?: WhoWorksHere) => { void createProject('', '', undefined, runsOn, undefined, folder, undefined, text, server?.id, undefined, newFolder, whoWorksHere) }}
                  onBringInSetup={startCanChooseFolder ? async (ids: string[], folder?: string, server?: StartServer, chats?: { chats: LocalChat[]; claudeDir?: string; schedules?: MacSchedule[] }) => { if (folder) await createProject('', '', undefined, undefined, undefined, folder, chats, undefined, server?.id, ids) } : undefined} />
              </div>
            </div>
          ) : !selected ? (
            <>{sessionsLoading || remoteLoading ? <div className="grid h-full place-items-center text-sm text-muted-foreground"><Loader2 aria-hidden="true" className="mr-2 h-4 w-4 animate-spin" />{remoteLoading ? 'Opening project…' : 'Loading your work…'}</div> : !createOpen && <ProjectsEntry />}</>
          ) : error ? (
            <div className="grid h-full place-items-center p-6 text-center text-sm text-destructive">{error}</div>
          ) : (() => {
            const moveToolTabToRightPane = (toolTab: SidebarToolTab) => {
              if (toolTab.kind === 'page') return
              useSidebarToolTabsStore.getState().removeTab(toolTab.projectId, toolTab.id)
              if (toolTab.kind === 'terminal') {
                selectWorkspaceView('shell')
              } else {
                setWorkspaceViewTarget('files', 'dev_preview')
                selectWorkspaceView('files')
              }
            }
            const unpinSidebarToolTab = (toolTab: SidebarToolTab) => {
              useSidebarToolTabsStore.getState().removeTab(toolTab.projectId, toolTab.id)
            }
            const pinnedPageContext = sidebarToolTab?.kind === 'page'
              ? {
                  tab: sidebarToolTab,
                  projectId: selected.id,
                  workspacePath: selected.workspacePath,
                  tabId: tabId ?? undefined,
                  isLocal: isLocalPreviewWorkspace(selected.workspacePath),
                  isShared,
                  developerToolsActive,
                  onBack: closeSidebarToolTab,
                  onUnpin: () => unpinSidebarToolTab(sidebarToolTab),
                }
              : undefined
            const mobileCompanionSurface = isMobile && !isShared && !terminalConversation && !sidebarToolTab && Boolean(selected)
            const mobileWorkspaceActive = mobileCompanionSurface && !panelHidden && mobilePane === 'workspace'
            const projectDisplayName = selected.title.trim() || product.noun
            const activeCenterHeader = terminalConversation
              ? { node: <TerminalConversationHeader status={projectStatus} selection={terminalConversation} close={closeTerminalConversation} projectName={projectDisplayName} />, own: terminalConversation.owner }
              : sidebarToolTab
                ? {
                    node: (
                      <SidebarToolTabHeader
                        tab={sidebarToolTab}
                        showShell={showShell}
                        pageContext={pinnedPageContext}
                        onMoveToRightPane={sidebarToolTab.kind !== 'page' && !isShared && !chatOnly ? () => moveToolTabToRightPane(sidebarToolTab) : undefined}
                        onUnpin={() => unpinSidebarToolTab(sidebarToolTab)}
                        onClose={closeSidebarToolTab}
                      />
                    ),
                    own: false,
                  }
                : undefined
            const workChatTabsNode = !isShared && selected ? <WorkChatTabs key={selected.id} projectSession={selected} nativeHeader={activeCenterHeader} request={projectRequest} onRequestHandled={clearProjectRequest} hideAddAgent={firstChatPending} projectActionReady={projectReady} onImportAvailabilityChange={setImportAvailability} projectId={selected.id} projectName={projectDisplayName} canonicalTabId={canonicalTabId || ''} profileId={product.profileId} allowSideChats onOpenIdentity={!chatOnly && !projectUser ? () => { setWorkspaceViewTarget('identity', 'general'); selectWorkspaceView('identity') } : undefined} /> : null
            const rawChatContent = (
              <>
                {terminalConversation?.kind === 'ask' && terminalConversation.askAgent ? (
                  <DirectAskChat
                    key={JSON.stringify(['ask', terminalConversation.identity, terminalConversation.target.connection, terminalConversation.target.project, terminalConversation.askAgent.id])}
                    target={terminalConversation.target}
                    agent={terminalConversation.askAgent}
                    onBack={closeTerminalConversation}
                  />
                ) : terminalConversation?.kind === 'project' ? <ProjectAgentChat
                  key={JSON.stringify([terminalConversation.identity,terminalConversation.target,terminalConversation.agent.id])}
                  selection={{tab:terminalConversation.agent.id,title:terminalConversation.agent.name}}
                  target={terminalConversation.target} onStatus={updateProjectHeader}/>
                  : terminalConversation ? <TerminalConversation key={`${terminalConversation.identity}:${terminalConversation.target.connection}:${terminalConversation.target.project}:${terminalConversation.agent.id}`} selection={terminalConversation} /> : sidebarToolTab ? (
                  <SidebarToolTabCanvas
                    tab={sidebarToolTab}
                    workspacePath={selected.workspacePath}
                    chatTabId={tabId ?? undefined}
                    showShell={showShell}
                    isShared={isShared}
                    developerToolsActive={developerToolsActive}
                    onEnableDeveloperTools={product.profileId === 'work' && !isShared ? () => changeDeveloperTools('on') : undefined}
                    onOpenBrowserSettings={!isShared && !chatOnly ? () => selectWorkspaceView('browser') : undefined}
                    onMoveToRightPane={sidebarToolTab.kind !== 'page' && !isShared && !chatOnly ? () => moveToolTabToRightPane(sidebarToolTab) : undefined}
                    onBack={closeSidebarToolTab}
                    onUnpin={() => unpinSidebarToolTab(sidebarToolTab)}
                  />
                ) : tabId ? (
                  <div className="relative flex min-h-0 flex-1 flex-col">
                    {(chatOnly || projectUser) && chatOnlyLine ? <p role="note" className="shrink-0 border-b border-border px-4 py-2 text-xs text-muted-foreground">{chatOnlyLine}</p> : null}
                    {activeSSHOfflineReason ? (
                      <div role="status" className="flex shrink-0 items-center justify-between gap-2 border-b border-amber-500/30 bg-amber-500/10 px-4 py-2 text-xs text-amber-900 dark:text-amber-200">
                        <span className="min-w-0 truncate">Can&apos;t reach {activeOnlineProject?.machineName || activeOnlineProject?.name} — {activeSSHOfflineReason}</span>
                        <button type="button" onClick={() => { void useConnectedWorkStore.getState().refresh(true); setRemotePaneRetry(n => n + 1) }} className="shrink-0 rounded border border-amber-600/40 px-2 py-0.5 text-[11px] font-medium hover:bg-amber-500/15">Try again</button>
                      </div>
                    ) : null}
                    {justPinnedProject && justPinnedProject.projectId === selected.id ? (
                      <div role="status" data-testid="new-project-pinned-banner" className="flex shrink-0 items-center justify-between gap-2 border-b border-primary/25 bg-primary/5 px-4 py-1.5 text-xs text-foreground">
                        <span className="flex min-w-0 items-center gap-2">
                          <Pin aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-primary" />
                          <span className="min-w-0 truncate">
                            {justPinnedIsPinned
                              ? 'Pinned to your left menu so it stays easy to find.'
                              : 'Unpinned — it will stay under All projects once you switch away.'}
                          </span>
                        </span>
                        <span className="flex shrink-0 items-center gap-1.5">
                          <button
                            type="button"
                            onClick={() => {
                              const next = !justPinnedIsPinned
                              useProjectMenuHistoryStore.getState().setPinned(justPinnedProject.scope, justPinnedProject.key, next, next ? { first: true } : undefined)
                              console.info('[LEFT_MENU] event=new_project_pin_toggled', { project: justPinnedProject.projectId, pinned: next })
                            }}
                            className="rounded-md border border-border bg-card px-2 py-0.5 text-[11px] font-medium text-foreground hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                          >
                            {justPinnedIsPinned ? 'Unpin' : 'Pin again'}
                          </button>
                          <button
                            type="button"
                            aria-label="Dismiss pinned notice"
                            onClick={() => setJustPinnedProject(null)}
                            className="inline-flex h-5 w-5 items-center justify-center rounded text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                          >
                            <X aria-hidden="true" className="h-3.5 w-3.5" />
                          </button>
                        </span>
                      </div>
                    ) : null}
                    <TeammateFullChatBanner tabId={tabId} />
                    <BrainCitationProjectContext.Provider value={canOpenBrainCitations ? brainCitationProjectId : undefined}>
                    <ChatFilePaths.Provider value={chatFileScope}>
                    <ConversationImageRoot.Provider value={paneProject?.filesPath || paneProject?.workspacePath || selected.filesPath || selected.workspacePath}>
                    {!chatPrivateLine && <div data-work-chat-column data-teammate-transcript={teammateIdentity ? true : undefined} className="flex min-h-0 flex-1 flex-col overflow-hidden">
                    {teammateIdentity?.online === false && !teammateIdentity.hidden && teammateIdentity.ask.target && teammateIdentity.agentId ? <TeammateChatBackup target={teammateIdentity.ask.target} agentId={teammateIdentity.agentId} /> : worksElsewhere ? <CrewWorksElsewhere projectId={selected.id} /> : <ChatArea
                      tabId={deferredChatTabId}
                      compact
                      landingContent={chatEmptyLandingContent}
                      showProductSteerAction
                      // Code only, and only its owner: New chat replaces this project's conversation in the same
                      // tab (the server rotates the project's session), never a second, parallel chat.
                      showNewChatAction={!isWorkSessionRun(selected) && deferredChatTabId === canonicalTabId}
                    />}
                    </div>}
                    </ConversationImageRoot.Provider>
                    </ChatFilePaths.Provider>
                    </BrainCitationProjectContext.Provider>
                    {teammateIdentity && <TeamAgentAsk key={tabId} tabId={tabId} note={chatPrivateLine || undefined} />}
                  </div>
                ) : (
                  <div className={projectReady && !welcome ? 'h-full' : 'grid h-full place-items-center p-6 text-center text-sm text-muted-foreground'}>
                    {projectReady && welcome ? <div className="w-full self-start"><ProjectWelcome page={welcome} onStart={text => { pendingStart.current = text; requestFor('start') }} /><div className="mx-auto max-w-2xl px-6 text-left"><button type="button" className="rounded-md bg-primary px-4 py-2 text-primary-foreground" onClick={() => requestFor('start')}>Start a chat</button></div></div> : projectReady ? <StartPage mode="project" place={startSSHMachine?.name || startPlace} projectId={selected?.id} projectFolder={importAvailability?.projectId === selected?.id ? importAvailability.folder : undefined} canChooseFolder={false}
                      onSend={text => { pendingSend.current = text; requestFor('start') }}
                      onBringInSetup={importAvailability?.projectId === selected?.id && importAvailability.chats ? (ids: string[]) => importFolderSetup(selected.id, ids) : undefined}
                      onChatImported={chat => {
                        // Each chat brought in from the start page opens as an agent, with its history (#7241).
                        openAppProduct({ surface: 'work', id: selected.id, agent: chat.conversation_key.split(':chat:')[1] })
                        window.dispatchEvent(new CustomEvent('crew-agents-refresh', { detail: { projectId: selected.id } }))
                        void hydrateTabEvents(chat.session_id, { workspacePath: selected.workspacePath, preferChatHistory: true, fallbackToChatHistory: true })
                          .catch(err => console.error('[LOCAL_PROJECT] imported chat history load failed', err))
                      }}
                      setupResults={setupDone?.projectId === selected?.id ? setupDone.results : undefined} /> : <span><Loader2 className="mr-2 inline h-4 w-4 animate-spin" />Opening project…</span>}
                  </div>
                )}
              </>
            )
            const toolTabActive = Boolean(sidebarToolTab)
            const expandedTeamHub = !isWorkSessionRun(selected) && workspaceView === 'mcp' && accessPageOpen
            expandedTeamHubRef.current = expandedTeamHub
            const widePane = isWideCodePaneView(workspaceView) || expandedTeamHub
            // A pinned left-menu Terminal or Preview tab owns the full canvas; hide the right Changes/workspace
            // pane without changing panelOpen so switching back to a chat restores it immediately (#6512).
            const effectivePanelOpen = !panelHidden && !firstChatPending && !toolTabActive && (isShared || panelOpen)
            const teamHubFullWidth = expandedTeamHub && effectivePanelOpen && !teamHubChatOpen
            return (
            <ProductWorkspaceShell
              divider={null}
              splitRef={splitLayoutRef}
              compactContext={!isWorkSessionRun(selected) && workspaceView==='context'}
              compactSidePane={!isWorkSessionRun(selected) && isCompactSidePaneView(workspaceView) && !expandedTeamHub}
              sidePaneWidth={sidePaneWidth}
              onSidePaneResizeStart={!isWorkSessionRun(selected)
                ? isCompactSidePaneView(workspaceView) && !expandedTeamHub
                  ? startSidePaneResize
                  : expandedTeamHub
                    ? startTeamHubPaneResize
                    : workspaceView === 'dashboard'
                      ? startDashboardPaneResize
                      : widePane
                        ? startCodePaneResize
                        : undefined
                : undefined}
              onSidePaneResizeReset={expandedTeamHub ? resetTeamHubPaneWidth : workspaceView === 'dashboard' ? resetDashboardPaneWidth : widePane ? resetCodePaneWidth : resetSidePaneWidth}
              toolbarWhenPanelClosed={!isWorkSessionRun(selected) && !panelHidden && !firstChatPending}
              showToolbar={(!!terminalConversation || !!sidebarToolTab || !isShared) && !mobileCompanionSurface}
              chatOpen={!!terminalConversation || !!sidebarToolTab || panelHidden || firstChatPending || (!isShared && chatOpen && !teamHubFullWidth)} panelOpen={effectivePanelOpen} splitRatio={workspaceView === 'dashboard' ? splitRatio : expandedTeamHub ? teamHubSplitRatio : widePane ? codeSplitRatio : 0.5}
              retainWorkspace={!chatOnly}
              onCloseWorkspace={isShared || panelHidden || firstChatPending || toolTabActive ? undefined : handleCloseWorkspace}
              // Full-screen project pages (Autopilot) have Back to the chat; no edge Chat tab there (owner, 9 Dec).
              showChatReopenControl={!isShared && !teamHubFullWidth}
              mobilePane={terminalConversation || sidebarToolTab || panelHidden ? 'chat' : mobilePane}
              onMobilePaneChange={panelHidden || toolTabActive ? undefined : handleMobilePaneChange}
              onOpenChat={handleOpenChat} onOpenWorkspace={handleOpenWorkspace}
              tabs={isShared && terminalConversation ? <TerminalConversationHeader status={projectStatus} selection={terminalConversation} close={closeTerminalConversation} projectName={projectDisplayName} /> : isShared && sidebarToolTab ? activeCenterHeader?.node : workChatTabsNode || <div className="min-w-0 flex-1" />}
              toolbar={<><WorkWorkspaceToolbar tabId={tabId ?? undefined} onOpenChat={handleOpenChat} projectId={paneProject?.id ?? selected.id} mainProjectId={selected.id} sessionId={activeSessionId || ''} workspacePath={paneProject?.workspacePath ?? selected.workspacePath} view={workspaceView} onViewChange={selectWorkspaceView} enabledPanels={workspacePanels} readOnly={isWorkSessionRun(paneProject ?? selected)} projectUser={projectUser} showShell={showShell} hideMacOnly={Boolean(activeOnlineProject)} showActivityMonitor={!showProviders && !showSchedulesOverview && !adminPage} /></>}
              chatProps={chatPaneProps}
              workspaceProps={workspacePaneProps}
              chat={mobileCompanionSurface ? (
                <>
                  {workChatTabsNode && <div className="hidden" aria-hidden="true">{workChatTabsNode}</div>}
                  <MobileCompanion
                    projectId={selected.id}
                    projectName={projectDisplayName}
                    activeTabId={tabId}
                    activeSessionId={activeSessionId ?? null}
                    chatOnly={chatOnly}
                    isOnlineChat={activeChatRunsOnline}
                    onOpenWorkspace={!panelHidden ? () => selectWorkspaceView('context') : undefined}
                    chat={rawChatContent}
                  />
                </>
              ) : rawChatContent}
              workspace={<>
                  {mobileWorkspaceActive && (
                    <MobileWorkspaceHeader
                      projectName={projectDisplayName}
                      onBack={handleOpenChat}
                    />
                  )}
                  <div className="flex min-h-0 flex-1 flex-col">
                  {activeOnlineProject && !mainProjectPage && !remotePaneSession ? (
                    remotePaneError ? (
                      <div className="grid h-full place-items-center p-6 text-center text-sm text-muted-foreground" data-testid="remote-place-unreachable">
                        <div className="max-w-xs space-y-2">
                          <p className="font-medium text-foreground">Can&apos;t reach {activeOnlineProject.name}</p>
                          <p className="text-xs text-muted-foreground">{remotePaneError}</p>
                          <button type="button" onClick={() => { if (activeOnlineProject.kind === 'ssh') void useConnectedWorkStore.getState().refresh(true); setRemotePaneRetry(n => n + 1) }} className="rounded-md border border-border px-3 py-1.5 text-xs font-medium text-foreground hover:bg-muted">Try again</button>
                        </div>
                      </div>
                    ) : (
                      <div className="grid h-full place-items-center text-sm text-muted-foreground"><span className="inline-flex items-center gap-2"><Loader2 className="h-4 w-4 animate-spin" />Opening {activeOnlineProject.name}…</span></div>
                    )
                  ) : panelProject && (projectReady || tabId || !!terminalConversation || isWorkSessionRun(panelProject)) ? (
                    <><span hidden data-ui-view-mounted /><WorkWorkspacePane
                        key={`${panelProject.id}:${workspaceViewRefresh}`}
                        workspacePath={panelProject.workspacePath}
                        filesPath={panelProject.filesPath}
                        filesName={panelProject.filesName}
                        projectId={panelProject.id}
                        projectTitle={panelProject.title}
                        tabId={deferredChatTabId ?? ''}
                        canonicalTabId={panelProject.id === selected.id ? (canonicalTabId ?? undefined) : undefined}
                        onOpenChat={handleOpenChat}
                        view={workspaceView}
                        onViewChange={selectWorkspaceView}
                        onAccessPageChange={setAccessPageOpen}
                        enabledPanels={workspacePanels}
                        shared={panelProject.id === selected.id ? sharedWorkspaceOwner : (panelProject.shared && !panelProject.shared.canBuild ? { ownerId: panelProject.shared.ownerId, ownerUsername: panelProject.shared.ownerUsername } : undefined)}
                        projectUser={projectUser}
                        showShell={showShell}
                        hideMacOnly={Boolean(activeOnlineProject) && !mainProjectPage}
                        mainProjectId={selected.id}
                        mainWorkspacePath={selected.workspacePath}
                        projectLLMConfig={panelProject.llmConfig}
                        selectedGlobalSecrets={panelProject.selectedGlobalSecrets}
                        nativeAgentTools={!!panelProject.nativeAgentTools}
                        onNativeAgentToolsChange={changeNativeAgentTools}
                        developerTools={product.profileId === 'work' ? developerTools : undefined}
                        onDeveloperToolsChange={product.profileId === 'work' ? changeDeveloperTools : undefined}
                        onAppsSaved={handleAppsSaved}
                        onSelectedServersChange={changeSelectedServers}
                        onSelectedSkillsChange={changeSelectedSkills}
                        onSelectedGlobalSecretsChange={changeSelectedGlobalSecrets}
                        onUpdateIdentity={changeProjectIdentity}
                        onDeleteRequest={panelProject.id === selected.id && !panelProject.shared && !selected.shared ? openProjectDeleteDialog : undefined}
                      /></>
                  ) : (
                    <div className="grid h-full place-items-center text-sm text-muted-foreground">Opening workspace…</div>
                  )}
                  </div>
              </>}
            />
            )
          })()}
        </div>
      </div>
    </div>
    </DeveloperModeContext.Provider>
    </ProjectProductProvider>
  )
}

export function WorkSurface({ product = CREW_PRODUCT }: { product?: ProjectProductConfig } = {}) {
  const userId = useAuthStore(state => state.user?.id ?? 'local')
  const activeWorkspaceId = useWorkspaceConnectionStore(state => state.activeWorkspaceId)
  return <WorkSurfaceContent key={`${product.profileId}:${activeWorkspaceId}:${userId}`} product={product} />
}
