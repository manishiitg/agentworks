import { encodeSharedAssetPath } from '../../utils/sharedLinks'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { remoteProjectConnection } from '../../utils/remoteSessions'
import { crewProjectMenuItems } from './crewProjectMenu'
import { findAdmittedCrewMenuItem, navigateCrewMenuItem } from './crewMenuNavigation'
import { isLocalDeployment } from '../productSurfaceConfig'
import { PROJECT_MENU_RECENT_LIMIT, projectMenuHistoryScope, useProjectMenuHistoryStore } from '../../stores/useProjectMenuHistoryStore'
import { workWorkspacePanels } from './workWorkspacePanels'
import { WorkContextPanel } from './WorkContextPanel'
import { WorkspacePanelHeader } from '../../components/workspace/WorkspacePanelHeader'
import { WorkspacePanelNavigationProvider } from '../../components/workspace/WorkspacePanelNavigation'
import { Suspense, lazy, memo, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { DashboardCreateDraftButton } from '../../components/workflow/DashboardEmptyState'
import { TooltipProvider } from '../../components/ui/tooltip'
import { TeamMonitor } from '../../components/workspace/TeamMonitor'
import { setWorkspaceViewTarget, useWorkspaceViewTarget } from '../../hooks/useWorkspaceViewTarget'
import { useRegisterPanelSwitcher } from '../../stores/usePanelSwitcherStore'
import api, { agentApi } from '../../services/api'
import type { DeveloperToolsMode, PresetLLMConfig } from '../../services/api-types'
import { useChatStore } from '../../stores/useChatStore'
import { useWorkspaceStore } from '../../stores/useWorkspaceStore'
import { BrowserWorkspacePanel } from '../../components/workflow/BrowserWorkspacePanel'
import type { BrowserAutomationMode } from '../../components/BrowserAutomationSettings'
import { isBrowserCDPEnabled } from '../../utils/runtimeCapabilities'
import { openWorkspacePaneChatWithDraft, sendWorkspacePaneMessageToChat } from '../../utils/workspacePaneChat'
import type { ProductIdentityPatch } from '../../platform/chat/productProjects'
import { PreviousChatHistoryPanel } from '../../components/PreviousChatHistoryPanel'
import { useResumePreviousChat } from '../../hooks/useResumePreviousChat'
import { WorkIdentityPanel } from './WorkIdentityPanel'
import { WorkIntegrationsPanel } from './WorkIntegrationsPanel'
import { isWorkWorkspaceViewEnabled } from './workViewGating'
import { WorkSkillsPanel } from './WorkSkillsPanel'
import { WorkMemoryPanel } from './WorkMemoryPanel'
import { CrewWorkflowPage } from './CrewWorkflowPage'
import { useWorkspaceConnectionStore } from '../../stores/useWorkspaceConnectionStore'
import { useAuthStore } from '../../stores/useAuthStore'
import { sharedCrewFileClient } from './sharedCrewFiles'
import { useProjectProduct } from './projectProduct'
import { useWorkFilesView } from './useWorkFilesView'
import { CodePaneTabs, codePaneTab, type CodePaneTab } from './CodePaneTabs'
import { readShellTabs } from './codeShellPanelHelpers'
import { useSidebarToolTabsStore } from './sidebarToolTabs'
import { useDevPreviewJobs } from './useDevPreviewJobs'
import type { DeveloperToolsState } from './useDeveloperTools'
import { OPEN_DEV_PREVIEW_EVENT } from '../../services/workspaceGit'

const SharedFilePreview = lazy(() => import('../../pages/SharedFile').then(module => ({ default: module.SharedFile })))
const DevPreviewPanel = lazy(() => import('../../components/workspace/DevPreviewPanel').then(module => ({ default: module.DevPreviewPanel })))

const PullRequestPanel = lazy(() => import('../../components/workspace/PullRequestPanel').then(module => ({ default: module.PullRequestPanel })))
const ReplyChangesPanel = lazy(() => import('../../components/workspace/ReplyChangesPanel').then(module => ({ default: module.ReplyChangesPanel })))
const ReplyFileViewer = lazy(() => import('../../components/workspace/ReplyFileViewer').then(module => ({ default: module.ReplyFileViewer })))
const ChatFileReview = lazy(() => import('../../components/workspace/ChatFileReview.tsx').then(module => ({ default: module.ChatFileReview })))
const CostsPopup = lazy(() => import('../../components/workflow/CostsPopup'))
const AutomationHubPanel = lazy(() => import('../../components/automation/AutomationHubPanel').then(module => ({ default: module.AutomationHubPanel })))
const CrewDashboardPanel = lazy(() => import('./CrewDashboardPanel').then(module => ({ default: module.CrewDashboardPanel })))
const DatabaseView = lazy(() => import('../../components/workflow/DatabaseView'))
const CodeShellPanel = lazy(() => import('./CodeShellPanel').then(module => ({ default: module.CodeShellPanel })))
const FileWorkspacePane = lazy(() => import('../../components/FileWorkspacePane').then(module => ({ default: module.FileWorkspacePane })))
const CodeFilesPanel = lazy(() => import('./CodeFilesPanel').then(module => ({ default: module.CodeFilesPanel })))

export type WorkWorkspaceView = 'context' | 'dashboard' | 'workflow' | 'memory' | 'database' | 'files' | 'browser' | 'costs' | 'schedules' | 'history' | 'identity' | 'mcp' | 'shell'

function sendWorkProjectPaneMessage(projectId: string, message: string, profileId = 'work') {
  return sendWorkspacePaneMessageToChat({ profileId, conversationKey: projectId, message })
}

// Panel lists live in products/productPanels.ts with every other product's panels.

export const WorkWorkspaceToolbar = memo(function WorkWorkspaceToolbar({ projectId = '', workspacePath, onViewChange, enabledPanels, readOnly, projectUser = false, showShell = false, showActivityMonitor = true, hideMacOnly = false, mainProjectId }: { sessionId?: string; projectId?: string; mainProjectId?: string; tabId?: string; onOpenChat?: () => void; workspacePath: string; view: WorkWorkspaceView; onViewChange: (view: WorkWorkspaceView) => void; enabledPanels?: Set<string>; readOnly?: boolean; projectUser?: boolean; showShell?: boolean; showActivityMonitor?: boolean; hideMacOnly?: boolean }) {
  // Both legacy origins use the merged Crew suggestion feature.
  const product = useProjectProduct()
  const user = useAuthStore(state => state.user)
  const server = useWorkspaceConnectionStore(state => state.activeWorkspaceId)
  const inventory = workWorkspacePanels({ profileId: product.profileId, readOnly: Boolean(readOnly), projectUser, showShell, enabledPanels })
  const admitted = [...inventory.views, ...inventory.ops, ...inventory.setup]
  const remoteConnId = projectId ? remoteProjectConnection(projectId) : undefined
  const isSSHProject = useConnectedWorkStore(state => Boolean(remoteConnId && state.connections?.some(entry => entry.id === remoteConnId && entry.kind === 'ssh')))
  const menuItems = crewProjectMenuItems({ panels: admitted, allowedProducts: user?.allowed_products, enabledPanels, projectId, mainProjectId, isSSHProject, hideMacOnly })
  useRegisterPanelSwitcher('work', [
    ...(!readOnly ? [{ id: 'context', label: 'Project menu' }] : []),
    ...menuItems.map(item => ({ id: item.id, label: item.label, group: item.group })),
  ], (key, section) => {
    if (key === 'context') { onViewChange('context'); return }
    const raw = key === 'mcp:slack' ? (isLocalDeployment() ? 'mcp:slack-account' : 'mcp:slack-bot') : section ? key + ':' + section : key
    const item = findAdmittedCrewMenuItem(raw, {
      panels: admitted,
      enabledPanels,
      projectId,
      mainProjectId,
      userId: user?.id,
      serverId: server,
      hideMacOnly,
    })
    if (!item) return
    useProjectMenuHistoryStore.getState().visit(projectMenuHistoryScope(server || 'local', user?.id || 'pending', product.profileId, projectId || workspacePath), item.id, PROJECT_MENU_RECENT_LIMIT)
    navigateCrewMenuItem(item, { projectId, workspacePath, onOpen: onViewChange })
  })

  return <div data-tour="work-tools" className="order-last ml-auto flex shrink-0 items-center gap-1">
    <TooltipProvider delayDuration={150}>
      {showActivityMonitor && <TeamMonitor />}
    </TooltipProvider>
  </div>
})

export function WorkBrowserPanel({ tabId, workspacePath }: { tabId: string; workspacePath: string }) {
  const product = useProjectProduct()
  const savedMode = useChatStore(state => state.chatTabs[tabId]?.config.browserMode)
  const savedPort = useChatStore(state => state.chatTabs[tabId]?.config.cdpPort ?? 9222)
  const [browserMode, setBrowserMode] = useState<BrowserAutomationMode>(savedMode)
  const [canonicalSettings, setCanonicalSettings] = useState<{ mode: BrowserAutomationMode; port: number }>({
    mode: savedMode, port: savedPort,
  })
  const [cdpPort, setCdpPort] = useState(savedPort)
  useEffect(() => {
    let live = true
    api.get<{ mode: BrowserAutomationMode; port: number }>('/api/browser/workspace', {
      params: { workspace_path: workspacePath, profile_id: product.profileId },
    }).then(({ data }) => {
      if (live) { setCanonicalSettings(data); setBrowserMode(data.mode); setCdpPort(data.port) }
    }).catch(() => {})
    return () => { live = false }
  }, [workspacePath, product.profileId])
  const [cdpConnected, setCdpConnected] = useState<boolean | null>(null)
  const [cdpError, setCdpError] = useState<string | null>(null)
  const [cdpChecking, setCdpChecking] = useState(false)
  const [saving, setSaving] = useState(false)
  const dirty = browserMode !== canonicalSettings.mode || cdpPort !== canonicalSettings.port

  useEffect(() => {
    setBrowserMode(canonicalSettings.mode)
    setCdpPort(canonicalSettings.port)
  }, [canonicalSettings, tabId])

  const checkCdpConnection = useCallback(async (port: number) => {
    if (!isBrowserCDPEnabled()) {
      setCdpConnected(false)
      setCdpError('CDP is disabled on this server deployment.')
      return
    }
    setCdpChecking(true)
    setCdpConnected(null)
    setCdpError(null)
    try {
      const result = await agentApi.checkCdpPort(port)
      setCdpConnected(result.connected)
      setCdpError(result.connected ? null : result.error || null)
    } catch {
      setCdpConnected(false)
      setCdpError('Unable to check the CDP port.')
    } finally {
      setCdpChecking(false)
    }
  }, [])

  const save = useCallback(async () => {
    const store = useChatStore.getState()
    const current = store.getTab(tabId)
    const projectId = current?.metadata?.agentProfileProjectId
    setSaving(true)
    try {
      await api.post('/api/browser/workspace', { action: 'save', mode: browserMode, port: cdpPort }, {
        params: { workspace_path: workspacePath, profile_id: product.profileId },
      })
      setCanonicalSettings({ mode: browserMode, port: cdpPort })
      for (const tab of Object.values(store.chatTabs)) {
        if (tab.tabId !== tabId && (!projectId || tab.metadata?.agentProfileProjectId !== projectId)) continue
        store.setTabConfig(tab.tabId, { browserMode, cdpPort, enableBrowserAccess: browserMode !== 'none', useCdp: browserMode === 'cdp' })
      }
    } catch {
      store.addToast('Unable to save project browser settings', 'error')
    } finally {
      setSaving(false)
    }
  }, [browserMode, cdpPort, tabId, workspacePath, product.profileId])

  return (
    <BrowserWorkspacePanel
      chatContextTabId={product.profileId === 'work' ? tabId : undefined}
      workspacePath={workspacePath}
      onSendToAgent={message => sendWorkspacePaneMessageToChat({ tabId, message })}
      browserMode={browserMode}
      onBrowserModeChange={setBrowserMode}
      cdpPort={cdpPort}
      onCdpPortChange={setCdpPort}
      cdpConnected={cdpConnected}
      cdpError={cdpError}
      cdpChecking={cdpChecking}
      onCheckCdpConnection={checkCdpConnection}
      dirty={dirty}
      saving={saving}
      onSave={save}
      scopeNoun="project"
      profileId={product.profileId}
    />
  )
}

function WorkHistoryPane({
  workspacePath,
  profileId,
  projectId,
  canonicalTabId,
  itemNoun,
  activeSessionId,
  onSelectSession,
}: {
  workspacePath: string
  profileId: 'work'
  projectId: string
  canonicalTabId?: string
  itemNoun: string
  activeSessionId?: string
  onSelectSession: ReturnType<typeof useResumePreviousChat>
}) {
  // Prefer O(1) canonicalTabId lookup and memoize the fallback scan on the
  // chatTabs reference so streaming/event mutations never scan Object.values(chatTabs) (#7609).
  const fallbackRef = useRef<{ tabs: Record<string, unknown> | null; profileId: string; projectId: string; sessionId: string | undefined }>({
    tabs: null,
    profileId: '',
    projectId: '',
    sessionId: undefined,
  })
  const canonicalSessionId = useChatStore(state => {
    if (canonicalTabId) {
      return state.chatTabs[canonicalTabId]?.sessionId ?? undefined
    }
    const cached = fallbackRef.current
    if (cached.tabs === state.chatTabs && cached.profileId === profileId && cached.projectId === projectId) {
      return cached.sessionId
    }
    const found = Object.values(state.chatTabs).find(tab =>
      tab.metadata?.agentProfileId === profileId &&
      tab.metadata?.agentProfileProjectId === projectId &&
      tab.metadata?.agentProfileConversationKey === projectId &&
      tab.metadata?.isViewOnly !== true,
    )?.sessionId ?? undefined
    fallbackRef.current = { tabs: state.chatTabs, profileId, projectId, sessionId: found }
    return found
  })

  return <div className="flex h-full min-h-0 flex-col"><PreviousChatHistoryPanel
    workspacePath={workspacePath}
    activeSessionId={canonicalSessionId || activeSessionId}
    title="Chat history"
    emptyText={`No earlier chats for this ${itemNoun}.`}
    recentOnly
    includeAutomationChats
    allowOpen
    openOnRowClick
    runEntityType="product"
    productTriggerScope={{ profileId, projectId }}
    fill
    showAll
    actionLabel="Open"
    onSelectSession={onSelectSession}
  /></div>
}

export const WorkWorkspacePane = memo(function WorkWorkspacePane({ workspacePath, filesPath, filesName, projectId, projectTitle, tabId, canonicalTabId, view, enabledPanels, projectLLMConfig, selectedGlobalSecrets, onViewChange, onAccessPageChange, nativeAgentTools, onNativeAgentToolsChange, developerTools, onDeveloperToolsChange, onAppsSaved, onSelectedServersChange, onSelectedSkillsChange, onSelectedGlobalSecretsChange, onUpdateIdentity, onDeleteRequest, shared, projectUser = false, onOpenChat, showShell = false, hideMacOnly = false, mainProjectId, mainWorkspacePath }: { showShell?: boolean; hideMacOnly?: boolean; mainProjectId?: string; mainWorkspacePath?: string; workspacePath: string; filesPath?: string; filesName?: string; projectId: string; projectTitle: string; tabId: string; canonicalTabId?: string; view: WorkWorkspaceView; enabledPanels?: Set<string>; projectLLMConfig?: PresetLLMConfig; selectedGlobalSecrets: string[]; onViewChange: (view: WorkWorkspaceView) => void; onAccessPageChange?: (open: boolean) => void; nativeAgentTools?: boolean; onNativeAgentToolsChange?: (enabled: boolean) => Promise<unknown>; developerTools?: DeveloperToolsState; onDeveloperToolsChange?: (mode: DeveloperToolsMode) => Promise<unknown>; onAppsSaved?: () => void; onSelectedServersChange: (servers: string[]) => Promise<unknown>; onSelectedSkillsChange: (skills: string[]) => Promise<unknown>; onSelectedGlobalSecretsChange: (secrets: string[]) => Promise<unknown>; onUpdateIdentity: (patch: ProductIdentityPatch) => Promise<unknown>; onDeleteRequest?: () => void; onOpenChat?: () => void; shared?: { ownerId: string; ownerUsername?: string }; projectUser?: boolean }) {
  const readOnly = Boolean(shared)
  const accountKey = useAuthStore(state => `${state.user?.id || ''}:${state.user?.can_edit}`)
  const serverKey = useWorkspaceConnectionStore(state => state.activeWorkspaceId)
  const accessKey = `${serverKey}:${accountKey}:${workspacePath}:${Boolean(shared)}`
  const [projectAccess, setProjectAccess] = useState<{ key: string; canBuild: boolean } | null>(null)
  useEffect(() => {
    if (shared) return
    let cancelled = false
    void api.get<{ can_build: boolean }>('/api/workspace-access', { params: { workspace: workspacePath } })
      .then(({ data }) => {
        if (!cancelled) setProjectAccess({ key: accessKey, canBuild: data.can_build === true })
      })
      .catch(() => {
        if (!cancelled) setProjectAccess({ key: accessKey, canBuild: false })
      })
    return () => { cancelled = true }
  }, [accessKey, workspacePath, shared])
  const canEditConnections = !shared && projectAccess?.key === accessKey && projectAccess.canBuild
  const product = useProjectProduct()
  const noun = product.noun
  const ask = useCallback((message: string) => product.profileId === 'work'
    ? sendWorkspacePaneMessageToChat({ tabId, message })
    : sendWorkProjectPaneMessage(projectId, message, product.profileId), [product.profileId, projectId, tabId])
  const usesExistingFolder = Boolean(filesPath && filesPath !== workspacePath)
  const projectDisplayName = usesExistingFolder ? filesName : projectTitle

  const sharedFiles = useMemo(
    () => (readOnly ? sharedCrewFileClient(projectId, workspacePath, product.profileId) : null),
    [readOnly, projectId, workspacePath, product.profileId],
  )
  const [accessPage, setAccessPage] = useState(false)
  const [fullWidthAccess, setFullWidthAccess] = useState(false)
  useEffect(() => {
    onAccessPageChange?.(view === 'mcp' && accessPage && fullWidthAccess)
    return () => onAccessPageChange?.(false)
  }, [view, accessPage, fullWidthAccess, onAccessPageChange])
  // These pages draw their own back arrow beside their tabs, like Share, so the pane's title row is hidden (owner, 8 Nov).
  const ownHeaderView = view === 'workflow' || (view === 'schedules' && product.profileId === 'work')
  const [openLocalFilesSettings, setOpenLocalFilesSettings] = useState(false)
  const openHistoryChat = useResumePreviousChat()
  const activeSessionId = useChatStore(state => state.chatTabs[tabId]?.sessionId ?? undefined)
  const [filesView, selectFilesView] = useWorkFilesView(accessKey, workspacePath, activeSessionId || '', view === 'files')
  // The open Files list reloads when this chat's turn ends, so a file the agent made shows without Refresh (#6771).
  const turnRunning = useChatStore(state => state.chatTabs[tabId]?.isStreaming === true)
  const lastTurn = useRef({ tabId, running: turnRunning })
  useEffect(() => {
    const ended = lastTurn.current.tabId === tabId && lastTurn.current.running && !turnRunning
    lastTurn.current = { tabId, running: turnRunning }
    const workspace = useWorkspaceStore.getState()
    if (ended && view === 'files' && workspace.activeFolder) void workspace.refreshFiles(workspace.activeFolder)
  }, [tabId, turnRunning, view])
  useWorkspaceViewTarget('files', selectFilesView, view === 'files' && !!activeSessionId)
  const paneTab = product.profileId === 'work' && activeSessionId ? codePaneTab(view, filesView) : null
  const developerToolsActive = developerTools ? developerTools.active : true
  const devPreview = useDevPreviewJobs(workspacePath, product.profileId === 'work' && !readOnly && Boolean(activeSessionId) && paneTab !== null && developerToolsActive, paneTab === 'preview')
  useEffect(() => {
    if (!developerToolsActive && !developerTools?.loading && view === 'files' && filesView.kind === 'dev_preview') {
      selectFilesView('review')
    }
  }, [developerToolsActive, developerTools?.loading, view, filesView.kind, selectFilesView])
  useEffect(() => {
    if (product.profileId !== 'work' || readOnly || !activeSessionId) return
    const onOpenPreview = (event: Event) => {
      const detail = (event as CustomEvent<{ repo?: string; jobId?: string }>).detail
      const target = detail ? `dev-preview:${JSON.stringify({ repo: detail.repo, jobId: detail.jobId })}` : 'dev-preview'
      void developerTools?.refresh()
      void devPreview.refresh()
      if (view === 'files') { selectFilesView(target); return }
      setWorkspaceViewTarget('files', target)
      onViewChange('files')
    }
    window.addEventListener(OPEN_DEV_PREVIEW_EVENT, onOpenPreview)
    return () => window.removeEventListener(OPEN_DEV_PREVIEW_EVENT, onOpenPreview)
  }, [product.profileId, readOnly, activeSessionId, view, selectFilesView, onViewChange, devPreview.refresh, developerTools?.refresh])
  const selectPaneTab = (tab: CodePaneTab) => {
    if (tab === 'terminal') { onViewChange('shell'); return }
    const target = tab === 'changes' ? 'review' : tab === 'preview' ? 'dev-preview' : 'browse'
    if (view === 'files') { selectFilesView(target); return }
    setWorkspaceViewTarget('files', target)
    onViewChange('files')
  }
  // One Files view for everyone (owner, 5 Nov): the server's files_path decides its root, for a Team member the folder
  // the Team shares. The server leaves out team-setup.json, the Team's internal copy of the Crew setup.
  // Keep workflow code files opened from Workflow › Setup › Files open in this shared viewer (#4151, #7779).
  const keepWorkflowOpen = product.profileId === 'work' && !readOnly
  const renderServerFiles = () => <FileWorkspacePane showGit sourceControl={false} editorWorkspace={readOnly || hideMacOnly ? undefined : workspacePath} workspacePath={filesPath || workspacePath} onAsk={async message => { await ask(message) }} hiddenRootFolders={usesExistingFolder ? undefined : ['.git', 'node_modules', 'product.json', 'workflow.json']} hideManagedEntriesByDefault={!usesExistingFolder} rootName={filesName} title="Workspace" hideAddToChat hideRootActions editable testId="work-files-panel"
    keepOpenRoots={keepWorkflowOpen ? ['Workflow'] : undefined} />
  const admittedPanels = useMemo(() => {
    const contextPanels = workWorkspacePanels({ profileId: product.profileId, readOnly: Boolean(readOnly), projectUser, showShell, enabledPanels })
    return [...contextPanels.views, ...contextPanels.ops, ...contextPanels.setup]
  }, [product.profileId, readOnly, projectUser, showShell, enabledPanels])
  const navChatTarget = useMemo(() => ({ tabId }), [tabId])
  const dashboardChatTarget = useMemo(
    () => (product.profileId === 'work' ? { tabId } : { profileId: product.profileId, conversationKey: projectId }),
    [product.profileId, tabId, projectId],
  )
  const writableDeveloperToolsChange = !readOnly ? onDeveloperToolsChange : undefined

  const openFileSeqRef = useRef(0)
  const openProjectFile = async (filePath: string) => {
    const seq = ++openFileSeqRef.current
    selectFilesView('browse')
    const fileName = filePath.split('/').filter(Boolean).pop() || filePath
    const workspace = useWorkspaceStore.getState()
    workspace.setSelectedFile({ name: fileName, path: filePath })
    workspace.setBinaryFileData(null)
    workspace.setLoadingFileContent(true)
    workspace.setShowFileContent(true)
    workspace.expandFoldersForFile(filePath)
    void workspace.highlightFile(filePath)
    onViewChange('files')
    try {
      const response = await agentApi.getPlannerFileContent(filePath)
      if (openFileSeqRef.current !== seq) return
      if (!response.success || !response.data) throw new Error(response.message || 'Could not open the file.')
      workspace.setFileContent(String(response.data.content ?? ''))
    } catch (cause) {
      if (openFileSeqRef.current !== seq) return
      workspace.setShowFileContent(false)
      useChatStore.getState().addToast(cause instanceof Error ? cause.message : 'Could not open the file.', 'error')
    } finally {
      if (openFileSeqRef.current === seq) workspace.setLoadingFileContent(false)
    }
  }

  if (!isWorkWorkspaceViewEnabled(view, enabledPanels)) {
    return <div className="grid h-full place-items-center bg-background text-sm text-muted-foreground">No workspace view is enabled for this product.</div>
  }

  // Belt and braces behind the toolbar filter and the surface's view
  // fallback: a stale saved view or an agent-driven view request must never
  // render an owner-only panel (identity editors, transcripts, usage)
  // for someone else's Crew.
  if (view === 'shell' && !showShell) {
    return <div className="grid h-full place-items-center bg-background p-6 text-center text-sm text-muted-foreground">The terminal is only available to the owner of this Code.</div>
  }
  if (readOnly && view !== 'dashboard') {
    return <div className="grid h-full place-items-center bg-background p-6 text-center text-sm text-muted-foreground">This workspace view is only available to the {noun} owner.</div>
  }
  if (projectUser && view !== 'context' && view !== 'dashboard') {
    return <div className="grid h-full place-items-center bg-background p-6 text-center text-sm text-muted-foreground">This workspace view is only available to the {noun} owner.</div>
  }

  return (
    <WorkspacePanelNavigationProvider workspacePath={workspacePath} view={view} chatTarget={navChatTarget} onOpenChat={onOpenChat}>
    <div data-workspace-view={view} className="relative flex h-full min-h-0 flex-col bg-background">
      {/* The Access page has its own back arrow and tab bar, the same in the Mac app and on the website (owner, 5 Nov). */}
      {paneTab && (
        <CodePaneTabs
          active={paneTab}
          canResetActive={paneTab === 'files' && filesView.kind !== 'browse'}
          showTerminal={showShell}
          showPreview={devPreview.showPreviewTab}
          previewStatus={devPreview.indicator}
          projectMode={developerTools && !readOnly && onDeveloperToolsChange ? {
            active: developerToolsActive,
            onChange: async mode => {
              if (mode === 'off' && (paneTab === 'terminal' || paneTab === 'preview')) {
                selectPaneTab('changes')
              }
              await onDeveloperToolsChange(mode)
            },
          } : undefined}
          onPinToLeftMenu={
            !readOnly && product.profileId === 'work' && (paneTab === 'terminal' || paneTab === 'preview')
              ? () => {
                  const store = useSidebarToolTabsStore.getState()
                  if (paneTab === 'terminal') {
                    let shellTab = 1
                    try { shellTab = readShellTabs(projectId, window.localStorage).active } catch { /* default 1 */ }
                    store.addTerminalTab(projectId, { shellTab })
                  } else {
                    const runningUrl = devPreview.jobs.find(j => j.state === 'running' && j.url)?.url
                    store.addPreviewTab(projectId, { url: runningUrl || 'http://localhost:5173/' })
                  }
                  selectPaneTab('changes')
                }
              : undefined
          }
          onSelect={selectPaneTab}
          onClose={() => onViewChange('context')}
        />
      )}
      {!(view === 'mcp' && accessPage) && !ownHeaderView && !paneTab && <WorkspacePanelHeader workspacePath={workspacePath} view={view} title={view === 'context' ? 'Project menu' : admittedPanels.find(panel => panel.id === view)?.label ?? view} contextAllowed={!readOnly} onBack={() => onViewChange('context')} />}
      <div className="min-h-0 flex-1 overflow-hidden">
        {view==='context' && <WorkContextPanel reviewSessionId={activeSessionId} workspacePath={workspacePath} projectDisplayName={projectDisplayName} projectId={projectId} profileId={product.profileId} panels={admittedPanels} onOpen={onViewChange} enabledPanels={enabledPanels} hideMacOnly={hideMacOnly} mainProjectId={mainProjectId} mainWorkspacePath={mainWorkspacePath} restrictedContext={projectUser} developerToolsActive={developerTools ? developerToolsActive : undefined} onDeveloperToolsChange={writableDeveloperToolsChange} showProjectActions={product.profileId === 'work' && usesExistingFolder && developerToolsActive && !readOnly && !projectUser} dashboardChatTarget={dashboardChatTarget}/>}
        {view === 'files' && <Suspense fallback={<div className="grid h-full place-items-center text-sm text-muted-foreground">Loading…</div>}>{filesView.kind === 'dev_preview' ? <DevPreviewPanel key={workspacePath} workspacePath={workspacePath} tabId={tabId} jobs={devPreview.jobs} jobsLoading={devPreview.loading} jobsError={devPreview.error} initialRepo={filesView.repo} initialJobId={filesView.jobId} managedReposSupported={usesExistingFolder} onRefreshJobs={devPreview.refresh} onOpenBrowser={() => onViewChange('browser')} /> : filesView.kind === 'preview' ? <div className="h-full min-w-0 overflow-auto"><SharedFilePreview key={filesView.path} previewWorkspace={workspacePath} encodedPath={encodeSharedAssetPath(filesView.path)} onBack={() => selectFilesView('browse')} /></div> : filesView.kind === 'pr' && activeSessionId ? <PullRequestPanel key={`${accessKey}:${activeSessionId}:${filesView.repository}#${filesView.number}`} target={filesView} workspacePath={workspacePath} sessionId={activeSessionId} tabId={tabId} onBack={() => selectFilesView('review')} /> : filesView.kind === 'saved' ? <ReplyFileViewer key={JSON.stringify(filesView.selection)} selection={filesView.selection} tabId={tabId} onBack={() => selectFilesView('review')} /> : filesView.kind === 'reply' ? <ReplyChangesPanel key={`${accessKey}:${activeSessionId}:${filesView.reference.snapshotId}:${filesView.reference.checkoutId || ''}:${filesView.reference.historyScope || ''}`} reference={filesView.reference} tabId={tabId} onBrowse={() => selectFilesView('browse')} /> : filesView.kind === 'folder' ? <FileWorkspacePane key={`${accessKey}:folder:${filesView.repoRoot}`} showGit sourceControl={false} editorWorkspace={readOnly || hideMacOnly ? undefined : workspacePath} workspacePath={`${filesPath || workspacePath}/${filesView.repoRoot}`} onAsk={async message => { await ask(message) }} hiddenRootFolders={['.git', 'node_modules']} rootName={filesView.repoRoot.split('/').pop() || filesView.repoRoot} title={filesView.repoRoot} headerAction={<button type="button" onClick={() => selectFilesView('browse')} className="rounded-md px-2 py-1 text-xs text-muted-foreground hover:bg-muted hover:text-foreground">All files</button>} errorAction={<button type="button" onClick={() => selectFilesView('browse')} className="rounded-md bg-primary px-4 py-2 text-sm font-medium text-primary-foreground transition-colors hover:bg-primary/90">All files</button>} hideAddToChat hideRootActions editable testId="work-files-folder" /> : filesView.kind === 'changes' && activeSessionId ? <ChatFileReview onAsk={async message => { await ask(message) }} key={`${accessKey}:${activeSessionId}:${filesView.outsideGit}:${filesView.uncommitted}:${filesView.repoRoot}:${filesView.project}:${filesView.checkoutId}:${filesView.historyTab || ''}`} projectHistory={filesView.project} allChat={!filesView.project && !filesView.outsideGit && !filesView.uncommitted} initialCheckoutId={filesView.checkoutId} outsideGit={filesView.outsideGit} initialRepoRoot={filesView.repoRoot} initialHistoryTab={filesView.historyTab} projectDisplayName={projectDisplayName} developerToolsActive={developerToolsActive} onSwitchDeveloperMode={!readOnly && onDeveloperToolsChange ? mode => onDeveloperToolsChange(mode) : undefined} workspacePath={workspacePath} sessionId={activeSessionId} tabId={tabId} onBrowse={() => selectFilesView('browse')} /> : product.profileId === 'work' && !hideMacOnly ? <CodeFilesPanel key={activeSessionId || workspacePath} sessionId={activeSessionId || ''} serverFiles={renderServerFiles()} onAsk={async message => { await ask(message) }} /> : renderServerFiles()}</Suspense>}
        {view === 'shell' && showShell && <Suspense fallback={<div className="grid h-full place-items-center text-sm text-muted-foreground">Loading…</div>}><div className="flex h-full min-h-0 flex-col"><div className="min-h-0 flex-1"><CodeShellPanel projectId={projectId} chatContextTabId={product.profileId === 'work' ? tabId : undefined} /></div></div></Suspense>}
        {(view === 'identity' || view === 'memory') && <WorkIdentityPanel

          workspacePath={workspacePath}
          shared={Boolean(shared)}
          settingsView={view}
          onSettingsTabChange={tab => {
            const nextView = tab === 'general' ? 'identity' : 'memory'
            setWorkspaceViewTarget(nextView, tab)
            onViewChange(nextView)
          }}
          skillsPanel={<WorkSkillsPanel workspacePath={workspacePath} projectId={projectId} tabId={tabId} onOpenFile={filePath => { void openProjectFile(filePath) }} onSelectedSkillsChange={onSelectedSkillsChange} />}
          memoryPanel={<WorkMemoryPanel
            workspacePath={workspacePath}
            filesPath={filesPath}
            projectId={projectId}
            onOpenFile={filePath => { void openProjectFile(filePath) }}
            fileClient={sharedFiles ?? undefined}
            skillsEnabled={false}
            embedded
          />}
          projectId={projectId}
          projectTitle={projectTitle}
          tabId={tabId}
          openLocalFilesSettings={openLocalFilesSettings}
          onLocalFilesSettingsOpened={() => setOpenLocalFilesSettings(false)}
          selectedGlobalSecrets={selectedGlobalSecrets}
          projectLLMConfig={projectLLMConfig}
          enabledPanels={enabledPanels}
          nativeAgentTools={nativeAgentTools}
          onNativeAgentToolsChange={shared ? undefined : onNativeAgentToolsChange}
          developerTools={developerTools}
          onDeveloperToolsChange={shared ? undefined : onDeveloperToolsChange}
          onSelectedGlobalSecretsChange={onSelectedGlobalSecretsChange}
          onUpdateIdentity={onUpdateIdentity}
          onDeleteRequest={onDeleteRequest}
        />}
        {view === 'mcp' && <WorkIntegrationsPanel
          canEdit={canEditConnections}
          accessLoading={!shared && projectAccess?.key !== accessKey}
          onAppsSaved={onAppsSaved}
          key={workspacePath}
          workspacePath={workspacePath}
          projectId={projectId}
          projectTitle={projectTitle}
          tabId={tabId}
          enabledPanels={enabledPanels}
          onAsk={async message => { await ask(message) }}
          onAccessPage={setAccessPage}
          onFullScreen={setFullWidthAccess}
          onBack={() => onViewChange('context')}
        />}
        <Suspense fallback={<div className="grid h-full place-items-center text-sm text-muted-foreground">Loading…</div>}>
          {view === 'dashboard' && <CrewDashboardPanel
            projectId={projectId}
            workspacePath={workspacePath}
            publishedView
            emptyDescription={readOnly || projectUser ? "No app is available right now. Check again, or ask the project owner for help." : 'Live data, forms, agent actions and visual stories. Describe what your team needs in chat.'}
            emptyAction={!readOnly && !projectUser && <DashboardCreateDraftButton target={product.profileId === 'work' ? { tabId } : { profileId: product.profileId, conversationKey: projectId }} />}
          />}
          {view === 'database' && <DatabaseView workspacePath={workspacePath} />}
          {view === 'browser' && <WorkBrowserPanel tabId={tabId} workspacePath={workspacePath} />}
          {view === 'costs' && <CostsPopup projectMode workspacePath={workspacePath} runFolders={[]} selectedRunFolder={null} emptyHint="Send a message to see this project's usage here." />}
          {view === 'history' && <WorkHistoryPane
            workspacePath={workspacePath}
            profileId={product.profileId}
            projectId={projectId}
            canonicalTabId={canonicalTabId}
            itemNoun={product.itemNoun}
            activeSessionId={activeSessionId}
            onSelectSession={openHistoryChat}
          />}
          {view === 'workflow' && (canEditConnections
            ? <CrewWorkflowPage projectId={projectId} chatTabId={tabId} onBack={() => onViewChange('context')} />
            : <p className="p-6 text-sm text-muted-foreground">{projectAccess?.key !== accessKey ? 'Loading…' : 'Open this project’s chat or app.'}</p>)}
          {view === 'schedules' && <AutomationHubPanel
            onBack={() => onViewChange('context')}
            initialSection="schedules"
            entityType="product"
            workspacePath={workspacePath}
            // A Code's schedules and triggers are its owner's: they run as the
            // owner, so someone the Code is shared with only sees them.
            canManage={!(product.profileId === 'work' && shared)}
            scopeNoun="project"
            productTriggerScope={enabledPanels?.has('triggers') === false ? undefined : { profileId: product.profileId, projectId }}
            workflowScope={{ workflowId: projectId, workspacePath, label: projectTitle }}
            workflowsContent={canEditConnections ? <CrewWorkflowPage projectId={projectId} chatTabId={tabId} /> : undefined}
            onAskAI={async message => { await ask(message) }}
          />}
        </Suspense>
      </div>
    </div>
    </WorkspacePanelNavigationProvider>
  )
})
