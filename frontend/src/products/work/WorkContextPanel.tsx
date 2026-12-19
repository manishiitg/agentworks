import { hasTeamPanel } from './teamPanelKind'
import { memo, useCallback, useContext, useEffect, useRef, useState } from 'react'
import { Brain, Layers, ListChecks, Plug, Plus, RefreshCw, Route, Server, Users, Zap } from 'lucide-react'
import { openConnectedServers } from '../../components/workspace/ConnectedServersMenuItem'
import { WorkspacePanelVisibilityContext } from '../../components/workspace/WorkspacePanelToggle'
import { useCrewPanel } from './useCrewPanel'
import { useProjectDashboardPage } from './projectDashboardOpen'
import { ChatChangesRow } from '../../components/workspace/ChatChangesRow'
import { ProjectActionsRow } from '../../components/workspace/ProjectActionsRow'
import { ChatContextSection } from '../../components/workspace/ChatContextSection'
import { MachineStateSection } from './MachineStateSection'
import { ThisMacSection } from './ThisMacSection'
import { useDeveloperMode } from './useDeveloperTools'
import { WorkContextBrowser } from './WorkContextBrowser'
import { WorkspaceContextCard, WorkspaceContextRow as Row } from '../../components/workspace/WorkspaceContextCard'
import { WorkspaceDashboardMenu } from '../../components/workspace/WorkspaceDashboardMenu'
import { WorkspaceCompactGroup } from '../../components/workspace/WorkspaceCompactGroup'
import type { DashboardChatTarget } from '../../components/workflow/DashboardEmptyState'
import { setWorkspaceViewTarget } from '../../hooks/useWorkspaceViewTarget'
import { useAuthStore } from '../../stores/useAuthStore'
import { useChatStore } from '../../stores/useChatStore'
import { useWorkspaceConnectionStore } from '../../stores/useWorkspaceConnectionStore'
import { projectMenuHistoryScope } from '../../stores/useProjectMenuHistoryStore'
import { crewProjectMenuItems, type CrewMenuItem } from './crewProjectMenu'
import { findAdmittedCrewMenuItem, isSameRightPanelScope, navigateCrewMenuItem } from './crewMenuNavigation'
import type { ProductPanel } from '../productPanels'
import { isLocalDeployment } from '../productSurfaceConfig'
import type { WorkWorkspaceView } from './WorkWorkspacePane'
import { openCrewWorkflow } from './workflowRunNavigation'
import { openWorkspacePaneChatWithDraft, sendWorkspacePaneMessageToChat } from '../../utils/workspacePaneChat'
import { useTeamTab } from './teamApi'
import { CrewActivitySection } from './ActivitySection'
import { ProjectActivityRows, projectActivityLine, projectActivitySetupMessage } from './ProjectActivityRows'
import { openProjectTasksItem } from './ProjectTasksPage'
import { consumeSetupOpen, openCrewAccess } from './MacSharedAgents'
import { getAccountScopedStorageKey } from '../../utils/chatIdentity'
import { useSetupPromptHidden } from '../../components/workspace/SetupPrompt'
import { WorkContextSubmenu, type WorkContextHiddenSetup, type WorkContextMoreItem } from './WorkContextSubmenu'
import { OnlineAgentsSection } from './OnlineAgentsSection'
import { AgentRunsSection } from './AgentRunsSection'
import { crewTeamTitle, TEAM_SETUP_LINE, WorkContextAccessFooter } from './WorkContextAccessFooter'
import { WorkContextToolsStrip, type WorkContextToolItem } from './WorkContextToolsStrip'
import { LINKED_PROJECTS_CHANGED_EVENT } from './WorkLinkedProjectsPanel'
import { remoteProjectConnection } from '../../utils/remoteSessions'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { TID } from '../../testids'
import { useCompanyApps } from '../../components/integrations/useCompanyApps'
import { CompanyAppsPanelRow } from '../../components/integrations/CompanyAppsPanelRow'
import { OPEN_COMPANY_APP_SETUP_EVENT, type CompanyAppSetupRequest } from '../../components/integrations/CompanyAppsChatNotice'

// Memoized so WorkWorkspacePane state transitions (e.g., streaming turnRunning
// or projectAccess updates) do not re-render the full right-panel context tree
// when its props and WorkspacePanelVisibilityContext are unchanged (#7901).
export const WorkContextPanel = memo(function WorkContextPanel({ workspacePath, projectDisplayName, projectId = '', profileId = 'work', panels, onOpen, enabledPanels, developerToolsActive, onDeveloperToolsChange, showProjectActions = false, dashboardChatTarget, reviewSessionId, hideMacOnly = false, mainProjectId = projectId, mainWorkspacePath = workspacePath, restrictedContext = false }: {
  workspacePath: string
  projectDisplayName?: string
  reviewSessionId?: string
  projectId?: string
  profileId?: 'work'
  panels: ProductPanel<WorkWorkspaceView>[]
  onOpen: (view: WorkWorkspaceView) => void
  dashboardChatTarget?: DashboardChatTarget
  enabledPanels?: Set<string>
  developerToolsActive?: boolean
  onDeveloperToolsChange?: (mode: 'on' | 'off') => Promise<unknown>
  showProjectActions?: boolean
  hideMacOnly?: boolean
  /** The project open in the left menu. Team and Remote Control are always its own, whichever chat is open (owner, 9
   * Dec); files, connections and the rest follow the chat's own project, which is another one for an online or machine chat. */
  mainProjectId?: string
  mainWorkspacePath?: string
  /** Setup-locked online project member (crewRoleUser): show the Team panel and published apps without widening project setup/files/activity. */
  restrictedContext?: boolean
}) {
  const panelVisibility = useContext(WorkspacePanelVisibilityContext)
  const panelVisible = panelVisibility ? panelVisibility.open : true
  const expertMode = useDeveloperMode()
  const user = useAuthStore(state => state.user)
  const server = useWorkspaceConnectionStore(state => state.activeWorkspaceId)
  const scope = projectMenuHistoryScope(server || 'local', user?.id || 'pending', profileId, projectId || workspacePath)
  const allowed = (view: WorkWorkspaceView) => panels.some(item => item.id === view)
  const { data, error, refresh } = useCrewPanel(scope, projectId, workspacePath, panelVisible)
  const ownMain = mainProjectId === projectId
  const teamScope = ownMain ? scope : projectMenuHistoryScope(server || 'local', user?.id || 'pending', profileId, mainProjectId)
  const mainPanel = useCrewPanel(teamScope, mainProjectId, mainWorkspacePath, panelVisible && !ownMain)
  useEffect(() => {
    const onLinkedChanged = (event: Event) => {
      const detail = (event as CustomEvent<{ projectId?: string }>).detail
      if (!detail?.projectId || detail.projectId === projectId) refresh()
    }
    window.addEventListener(LINKED_PROJECTS_CHANGED_EVENT, onLinkedChanged)
    return () => window.removeEventListener(LINKED_PROJECTS_CHANGED_EVENT, onLinkedChanged)
  }, [projectId, refresh])
  // Teammates' shared agents, from the same Team read every screen shares (teamApi watchTeamTab).
  const teamState = useTeamTab(panelVisible ? (mainProjectId || undefined) : undefined, undefined, 'sidebar')

  const collapseKey = JSON.stringify(['agentworks.team-collapsed', user?.id, server, teamState.target?.connection, teamState.target?.project || mainProjectId])
  const readCollapsed = () => { try { return localStorage.getItem(collapseKey) === '1' } catch { return false } }
  const [collapse, setCollapse] = useState<{ key: string; value: boolean }>(() => ({ key: collapseKey, value: readCollapsed() }))
  const collapsed = collapse.key === collapseKey ? collapse.value : readCollapsed()
  const teamActive = hasTeamPanel(teamState.view)
  const showTeam = !teamActive || !collapsed
  const saveCollapsed = (value: boolean) => {
    setCollapse({ key: collapseKey, value })
    try { localStorage.setItem(collapseKey, value ? '1' : '0') } catch { /* Optional view preference. */ }
  }

  const [needs, setNeeds] = useState<{ key: string; count: number }>()
  const onNeedsCount = useCallback((count: number) => setNeeds(current => current?.key === collapseKey && current.count === count ? current : { key: collapseKey, count }), [collapseKey])
  const [teamPerson, setTeamPerson] = useState<{ scope: string; id?: string }>()
  const selectedPerson = teamPerson?.scope === teamScope ? teamPerson.id : undefined
  const selectPerson = (id?: string) => {
    console.info('[TEAM_VIEW]', { project: mainProjectId, event: 'person_selected', person: id || '', outcome: id ? 'opened' : 'closed' })
    saveCollapsed(false)
    setTeamPerson({ scope: teamScope, id })
  }
  // The Ask view names its agent here, so the panel that shows it (the card, not the menu row) knows which one (#3084).
  // Handle both a visible sidebar and one mounted after the chat action.
  useEffect(() => {
    if (!panelVisible || !teamState.view?.team.on) return
    const openSetup = () => {
      if (!consumeSetupOpen(mainProjectId)) return
      selectPerson(undefined)
      console.info('[TEAM_SETUP]', { event: 'open_inline', project: mainProjectId })
    }
    openSetup()
    window.addEventListener('agentworks:open-crew-access', openSetup)
    return () => window.removeEventListener('agentworks:open-crew-access', openSetup)
  }, [panelVisible, mainProjectId, teamState.view?.team.on, collapseKey, teamScope]) // eslint-disable-line react-hooks/exhaustive-deps

  const section = (id: string) => data?.sections.find(item => item.id === id)
  const access = (ownMain ? data : mainPanel.data)?.sections.find(item => item.id === 'access')?.access
  const accessTree = access?.tree || []
  const apps = (data?.sections || []).flatMap(item => item.rows).filter(row => row.destination?.startsWith('mcp:'))
  const documents = (section('dashboards')?.rows || []).filter(row => !row.artifact).map((row, order) => ({ id: row.id, title: row.label, path: row.path!, order, motion: row.motion, artifact: row.artifact }))
  const browserRow = section('browser')?.rows[0]
  const browser = { connected: browserRow?.connected === true, name: browserRow?.label === 'Browser' ? undefined : browserRow?.label, label: browserRow?.detail || (section('browser')?.error ? 'Unable to check' : 'Checking…') }
  const remoteConnId = projectId ? remoteProjectConnection(projectId) : undefined
  const sshMachine = useConnectedWorkStore(state => remoteConnId ? state.connections?.find(entry => entry.id === remoteConnId && entry.kind === 'ssh') : undefined)
  // Which browser an agent uses is only worth saying when it isn't this computer's (owner, 11 Dec, #7105).
  const onThisMac = isLocalDeployment() && !remoteConnId
  const menuOptions = { panels, enabledPanels, projectId, mainProjectId, isSSHProject: Boolean(sshMachine), hideMacOnly }
  const inventory = crewProjectMenuItems({ ...menuOptions, allowedProducts: user?.allowed_products })
  const byId = new Map(inventory.map(item => [item.id, item]))
  const accessItems = inventory.filter(item => item.group === 'Share' && item.view === 'mcp')
  const integrations = inventory.filter(item => item.id === 'browser' || item.group === 'Integrations' || (item.view === 'mcp' && item.group === 'Use'))
  const [menu, setMenu] = useState<{ scope: string; view: 'full' | 'integrations' }>()

  const [activityHidden, hideActivity] = useSetupPromptHidden(getAccountScopedStorageKey(`agentworks.project-activity-hidden:${projectId}`, user?.id ?? null))
  const [teamHidden, hideTeam] = useSetupPromptHidden(getAccountScopedStorageKey(`agentworks.team-prompt-hidden:${mainProjectId}`, user?.id ?? null))
  const addToast = useChatStore(state => state.addToast)

  const showMenu = (view: 'full' | 'integrations') => {
    if (!isSameRightPanelScope(user?.id, server)) return
    setMenu({ scope, view })
  }
  const open = (item: CrewMenuItem) => {
    // Recheck account/product admission if access changed while the menu was open.
    const admitted = findAdmittedCrewMenuItem(item.id, { ...menuOptions, userId: user?.id, serverId: server })
    if (!admitted) return
    navigateCrewMenuItem({ ...admitted, target: item.target ?? admitted.target, reportPath: item.reportPath ?? admitted.reportPath }, {
      projectId: mainProjectId,
      workspacePath,
      onOpen,
      directTeamAccess: true,
    })
  }
  const openID = (id: string) => { const item = byId.get(id); if (item) open(item) }

  const isActiveAutomationRow = (detail?: string) => !/^(Paused|Completed)\b/i.test((detail || '').trim())
  const workflowRows = section('workflow')?.rows.filter(row => row.destination === 'workflow') ?? []
  const allScheduleRows = section('schedules')?.rows ?? []
  const allWatcherRows = section('watchers')?.rows ?? []
  const activeScheduleRows = allScheduleRows.filter(row => isActiveAutomationRow(row.detail))
  const activeWatcherRows = allWatcherRows.filter(row => isActiveAutomationRow(row.detail))
  const activeAutomationCount = activeScheduleRows.length + activeWatcherRows.length
  const totalAutomationRows = allScheduleRows.length + allWatcherRows.length
  const automationChips = [
    { key: 'schedules', label: activeScheduleRows.length === 1 ? 'active schedule' : 'active schedules', count: activeScheduleRows.length },
    { key: 'watchers', label: activeWatcherRows.length === 1 ? 'active watcher' : 'active watchers', count: activeWatcherRows.length },
    { key: 'workflow', label: workflowRows.length === 1 ? 'workflow' : 'workflows', count: workflowRows.length },
  ].filter(chip => chip.count > 0)
  const automationCount = activeAutomationCount
  // The Workflow row opens in place and lists the Crew's workflows (owner, 19 Nov); each opens its own page.
  // An online row lives on the Team, not on this Mac: it opens the workflows page, where it is listed.
  const openWorkflow = (rowId: string) => { if (rowId.startsWith('workflow:')) openCrewWorkflow(projectId, rowId.replace(/^workflow:/, '')); openID('workflow') }
  const newWorkflow = dashboardChatTarget ? () => { void openWorkspacePaneChatWithDraft({ ...dashboardChatTarget, message: 'I want to create a new workflow. Ask me what it should do, then build it.' }).catch(() => openID('workflow')) } : undefined
  const openAutomation = (target: string) => { const item = byId.get('schedules'); if (item) open({ ...item, target }) }
  const activityAgent = dashboardChatTarget ? (message: string) => { void openWorkspacePaneChatWithDraft({ ...dashboardChatTarget, message }).catch(() => openAutomation('conditions')) } : undefined
  const workflowMenuRow = byId.has('workflow') && (workflowRows.length === 0
    ? <Row icon={Route} detail={data?.details.workflow} onClick={() => openID('workflow')}>Workflow</Row>
    : <WorkspaceCompactGroup key={`${scope}:workflows`} title="Workflows" icon={Route} detail={String(workflowRows.length)}>
      {workflowRows.map(row => <Row key={row.id} icon={Route} detail={row.detail} onClick={() => openWorkflow(row.id)}>{row.label}</Row>)}
      {newWorkflow && <Row icon={Plus} onClick={newWorkflow}>New workflow</Row>}
    </WorkspaceCompactGroup>)

  const teamLines = accessTree.filter(line => line.group === 'team' && line.kind !== 'team' && line.kind !== 'team_live')
  const noTeamYet = teamState.view?.panel_kind !== 'own_space' && !teamActive && !access?.co_owners && !teamState.error && !teamLines.length
  const teamItem = accessItems.find(item => item.id === 'mcp:team')
  const remoteItem = accessItems.find(item => item.id === 'mcp:online')
  const artifactsItem = accessItems.find(item => item.id === 'mcp:artifacts')
  const hiddenSetups: WorkContextHiddenSetup[] = restrictedContext ? [] : [
    ...(activityHidden && activityAgent && section('activity')?.rows.length === 0 ? [{ id: 'activity', icon: ListChecks, title: 'Autopilot', line: projectActivityLine, action: 'Set up', onClick: () => activityAgent(projectActivitySetupMessage) }] : []),
    ...(teamHidden && noTeamYet && teamItem && !access?.co_owners ? [{ id: 'team', icon: teamItem.icon, title: crewTeamTitle(accessTree, teamItem), line: TEAM_SETUP_LINE, action: teamState.unbound ? 'Start or join a Team' : teamState.view?.team_panel?.company_teams ? 'Add people' : 'Start a Team', onClick: () => open(teamItem) }] : []),
    // Link this Mac to a company server without starting a Team (owner, 8 Dec): opens the Servers page. Only the Mac
    // app's own window manages servers.
    ...(window.electronAPI?.getDesktopConnection?.() === 'local' ? [{ id: 'server', icon: Server, title: 'Server', line: 'Link this Mac to your company server, no Team needed', action: 'Connect', onClick: () => openConnectedServers() }] : []),
  ]

  const macElsewhere = data?.mac_elsewhere === true
  // Company apps (#6340, owner's pick A + B): the panel lists the ones that need this person, the plug button counts them.
  const companyAppsOn = !restrictedContext && panelVisible && !macElsewhere && byId.has('mcp:connected')
  const openCompanySetup = (screen: string) => { const item = byId.get(screen); if (item) open(item); else showMenu('integrations') }
  const companyApps = useCompanyApps(workspacePath, companyAppsOn, openCompanySetup)
  // Connect in the chat's Organization notice opens the same setup screen here (Google apps, Slack as me).
  const openCompanySetupRef = useRef(openCompanySetup)
  openCompanySetupRef.current = openCompanySetup
  useEffect(() => {
    const onOpenSetup = (event: Event) => {
      const detail = (event as CustomEvent<CompanyAppSetupRequest>).detail
      if (!detail || detail.handled) return
      detail.handled = true
      console.info('[COMPANY_APPS]', { event: 'chat_notice_open_setup', screen: detail.screen })
      openCompanySetupRef.current(detail.screen)
    }
    window.addEventListener(OPEN_COMPANY_APP_SETUP_EVENT, onOpenSetup)
    return () => window.removeEventListener(OPEN_COMPANY_APP_SETUP_EVENT, onOpenSetup)
  }, [])
  const companyToConnect = companyAppsOn ? companyApps.data?.to_connect ?? 0 : 0
  const hasChangesRow = Boolean(!macElsewhere && reviewSessionId && allowed('files'))
  const standardMode = developerToolsActive === false
  const githubRow = section('github')?.rows[0]
  const isDevOnlyMenuItem = (id: string) => (
    id === 'database' ||
    id === 'workflow' ||
    id === 'shell' ||
    id === 'memory:skills' ||
    id === 'costs' ||
    id === 'mcp:connected' ||
    id === 'mcp:available' ||
    id === 'mcp:cli' ||
    id === 'mcp:secrets' ||
    id === 'mcp:linked-projects' ||
    (id === 'mcp:github' && githubRow?.connected !== true)
  )
  const visibleInventory = standardMode ? inventory.filter(item => !isDevOnlyMenuItem(item.id)) : inventory
  const visibleIntegrations = standardMode ? integrations.filter(item => !isDevOnlyMenuItem(item.id)) : integrations
  const computerState = access?.place
  const theirs = access?.role === 'member' || access?.role === 'shared'
  const moreOrder: Array<{ id: string; label?: string; detail?: string; skip?: boolean }> = [
    { id: 'database', skip: macElsewhere || standardMode },
    { id: 'costs', skip: standardMode },
    { id: 'files', skip: macElsewhere || hasChangesRow },
    { id: 'shell', skip: macElsewhere || hasChangesRow || standardMode },
    { id: 'identity:general', label: 'Settings' },
  ]
  const moreItems: WorkContextMoreItem[] = moreOrder.flatMap(entry => {
    if (entry.skip) return []
    const item = byId.get(entry.id)
    if (!item) return []
    return [{
      id: item.id,
      label: entry.label ?? item.label,
      icon: item.icon,
      detail: entry.detail,
      onClick: () => open(item),
    }]
  })

  // Access is one full-panel page in the Mac app and on the website (owner, 5 Nov: the same Team screens everywhere),
  // with Who can use it where the server lists it; it is never a smaller copy inside this menu.
  if (menu?.scope === scope) {
    return <WorkContextSubmenu
      view={menu.view}
      scope={scope}
      workspacePath={workspacePath}
      inventory={visibleInventory}
      integrations={macElsewhere ? [] : visibleIntegrations}
      apps={apps}
      details={data?.details}
      documents={documents}
      browser={browser}
      dashboardChatTarget={dashboardChatTarget}
      workflowMenuRow={standardMode ? null : workflowMenuRow}
      setups={hiddenSetups}
      moreItems={moreItems}
      developerToolsHidden={standardMode}
      onOpenDeveloperToolsSettings={byId.has('identity:general') ? () => openID('identity:general') : undefined}
      onOpen={open}
      onOpenAutomation={openAutomation}
      onBack={() => setMenu(undefined)}
    />
  }

  const changesStorageKey = JSON.stringify(['agentworks.changes-panel', server || 'local', user?.id || 'pending', workspacePath])
  const actionsStorageKey = JSON.stringify(['agentworks.actions-panel', server || 'local', user?.id || 'pending', workspacePath])
  const changes = !restrictedContext && reviewSessionId && allowed('files') ? <ChatChangesRow
    key={`${scope}:${reviewSessionId}`}
    workspacePath={workspacePath}
    projectDisplayName={projectDisplayName}
    onAskAgent={dashboardChatTarget ? message => sendWorkspacePaneMessageToChat({ ...dashboardChatTarget, message }).then(() => undefined) : undefined}
    section={section('changes')}
    chatSessionId={reviewSessionId}
    storageKey={changesStorageKey}
    onTerminal={allowed('shell') ? () => onOpen('shell') : undefined}
    github={byId.has('mcp:github') && githubRow ? { connected: githubRow.connected === true, login: githubRow.login, orgs: githubRow.orgs, onOpen: () => openID('mcp:github') } : undefined}
    onOpenFiles={() => {
      if (!isSameRightPanelScope(user?.id, server)) return
      setWorkspaceViewTarget('files', 'browse')
      onOpen('files')
    }}
    onOpenVersionHistory={tab => {
      if (!isSameRightPanelScope(user?.id, server)) return
      setWorkspaceViewTarget('files', tab === 'backup' ? 'review-backup' : tab === 'history' ? 'review-history' : 'review')
      onOpen('files')
    }}
    onRefresh={refresh}
    projectMode={developerToolsActive !== undefined && onDeveloperToolsChange ? { active: developerToolsActive, onChange: onDeveloperToolsChange } : undefined}
    gitActions={showProjectActions ? (
      <ProjectActionsRow
        key={`${scope}:actions`}
        workspacePath={workspacePath}
        storageKey={actionsStorageKey}
        enabled={panelVisible}
        nested
        tabId={dashboardChatTarget && 'tabId' in dashboardChatTarget ? dashboardChatTarget.tabId : undefined}
        onOpenRepositories={byId.has('identity:general') ? () => {
          if (!isSameRightPanelScope(user?.id, server)) return
          setWorkspaceViewTarget('identity', 'repositories')
          onOpen('identity')
        } : undefined}
      />
    ) : undefined}
    onOpen={(repoRoot, changed) => {
      if (!isSameRightPanelScope(user?.id, server)) return
      setWorkspaceViewTarget('files', repoRoot === undefined ? 'review-uncommitted' : changed === false ? `folder:${encodeURIComponent(repoRoot)}` : `review-uncommitted:${encodeURIComponent(repoRoot)}`)
      onOpen('files')
    }}
  /> : null
  // Needs you sits at the very top of the panel, only while something waits (owner, 23 Nov).
  const activitySection = mainProjectId && !selectedPerson && <CrewActivitySection projectId={mainProjectId} team={teamState} enabled={panelVisible} onNeedsCount={onNeedsCount} onAsk={dashboardChatTarget ? message => { void openWorkspacePaneChatWithDraft({ ...dashboardChatTarget, message }).catch(() => undefined) } : undefined}/>

  const admittedApps = apps.filter(item => byId.has(item.destination!))
  const mcps = admittedApps.filter(item => item.destination === 'mcp:connected')
  const connectedMcps = mcps.filter(item => item.connected)
  const accounts = admittedApps.filter(item => item.destination !== 'mcp:connected')
  const connectedAccounts = accounts.filter(item => item.connected)
  const connectionsLoading = !section('connections')
  const connectionsUnavailable = !!section('connections')?.error
  const browserConnected = byId.has('browser') && browser.connected
  const connectedCount = (browserConnected ? 1 : 0) + connectedAccounts.length + (byId.has('mcp:connected') && !connectionsLoading && !connectionsUnavailable ? connectedMcps.length : 0)
  const hasConnectionAttention = connectionsUnavailable || admittedApps.some(item => item.attention) || companyToConnect > 0
  const namedConnected = [
    ...(browserConnected ? ['Browser'] : []),
    ...connectedAccounts.map(item => item.destination === 'mcp:slack-bot' ? 'Slack bot' : item.label),
  ]
  const connectionSummaryParts = [
    ...(namedConnected.length > 0 ? [namedConnected.slice(0, 2).join(', ')] : []),
    ...(byId.has('mcp:connected') && !connectionsLoading && !connectionsUnavailable && connectedMcps.length > 0 ? [`${connectedMcps.length} MCP${connectedMcps.length === 1 ? '' : 's'}`] : []),
  ]
  const connectionsHint = connectionsUnavailable
    ? 'Connections · Unavailable'
    : connectionsLoading
      ? 'Connections · Checking…'
      : connectionSummaryParts.length > 0
        ? `Connections · ${connectionSummaryParts.join(' · ')}`
        : 'Connections · Set up apps & MCPs'
  const connectionsTip = companyToConnect > 0 ? `${connectionsHint} · ${companyToConnect} organization service${companyToConnect === 1 ? '' : 's'} to connect` : connectionsHint

  const automationsHint = automationChips.length > 0
    ? `Automations · ${automationChips.map(chip => `${chip.count} ${chip.label}`).join(' · ')}`
    : totalAutomationRows > 0
      ? 'Automations · None active'
      : data?.details.automations
        ? `Automations · ${data.details.automations}`
        : 'Automations · None yet'

  const rcOn = computerState === 'mac' || computerState === 'online'
  const rcOffline = computerState === 'mac_off'
  const sharedHint = !computerState
    ? 'Shared project · Checking…'
    : rcOn
      ? 'Shared project · On — click for sharing details'
      : rcOffline
        ? 'Shared project · Mac offline'
        : 'Shared project · Sharing details'

  const artifactLines = (section('access')?.access?.tree || []).filter(line => line.kind === 'dashboard')
  const artifactsCount = artifactLines.reduce((sum, line) => sum + (line.count || 0), 0)
  const artifactsHint = artifactsCount > 0 ? `Artifacts · ${artifactsCount}` : 'Artifacts · None yet'

  const brainRows = section('brain')?.rows || []
  const brainCount = brainRows.length
  const brainHint = brainCount > 0
    ? `Brain · ${brainCount} ${brainCount === 1 ? 'repo' : 'repos'}`
    : 'Brain · GitHub Knowledge Bases'

  const canShowConnections = !restrictedContext && ((!macElsewhere && (byId.has('browser') || byId.has('mcp:connected') || admittedApps.length > 0 || integrations.length > 0 || hiddenSetups.length > 0)) || moreItems.length > 0)
  const canShowAutomations = !restrictedContext && !macElsewhere && (byId.has('workflow') || byId.has('schedules'))
  const toolStripItems: WorkContextToolItem[] = [
    ...(canShowConnections ? [{
      id: 'connections' as const,
      icon: Plug,
      hint: connectionsTip,
      count: connectedCount,
      statusDot: hasConnectionAttention ? 'warn' as const : undefined,
      testId: TID.CONTEXT_CONNECTIONS,
      onClick: () => showMenu('integrations'),
    }] : []),
    ...(canShowAutomations ? [{
      id: 'automations' as const,
      icon: Zap,
      hint: automationsHint,
      count: automationCount,
      testId: TID.CONTEXT_AUTOMATIONS,
      onClick: () => (byId.has('schedules') ? openAutomation('schedules') : openID('workflow')),
    }] : []),
    ...(theirs && remoteItem ? [{
      id: 'remote' as const,
      icon: Users,
      hint: sharedHint,
      statusDot: rcOn ? 'on' as const : rcOffline ? 'warn' as const : undefined,
      testId: TID.CONTEXT_REMOTE,
      onClick: () => open(remoteItem),
    }] : []),
    ...(!macElsewhere && artifactsItem ? [{
      id: 'artifacts' as const,
      icon: Layers,
      hint: artifactsHint,
      count: artifactsCount,
      testId: TID.CONTEXT_ARTIFACTS,
      onClick: () => open(artifactsItem),
    }] : []),
    ...(!macElsewhere && byId.has('mcp:brain') ? [{
      id: 'brain' as const,
      icon: Brain,
      hint: brainHint,
      count: brainCount,
      testId: TID.CONTEXT_BRAIN,
      onClick: () => openID('mcp:brain'),
    }] : []),
  ]
  const toolStripAttention = theirs && remoteItem && rcOffline ? 'Shared project · Mac offline' : undefined

  const teamAccessItems = accessItems.filter(item => item.id !== 'mcp:online' && item.id !== 'mcp:artifacts')
  const showAccessFooter = teamActive || (!restrictedContext && teamAccessItems.length > 0 && !(noTeamYet && teamHidden && teamAccessItems.every(item => item.id === 'mcp:team')))
  const brainPanelAvailable = Boolean(ownMain && !restrictedContext && !macElsewhere && byId.has('mcp:brain') && access?.role !== 'user')

  // Without a Team block, online agents still show here: they are nowhere in the left menu (#9057).
  const teamMenu = !showAccessFooter ? !restrictedContext && <OnlineAgentsSection /> : <WorkContextAccessFooter
      projectId={mainProjectId}
      scope={teamScope}
      access={access}
      accessItems={teamAccessItems}
      teamState={teamState}
      selectedPerson={selectedPerson}
      showTeam={showTeam}
      needsCount={needs?.key === collapseKey ? needs.count : 0}
      noTeamYet={noTeamYet}
      teamHidden={teamHidden}
      workspacePath={mainWorkspacePath}
      brainPanelAvailable={brainPanelAvailable}
      onOpen={open}
      onPlugins={byId.has('memory:skills') ? () => openID('memory:skills') : undefined}
      onSelectPerson={selectPerson}
      onToggleTeamCollapsed={() => { saveCollapsed(!collapsed); setTeamPerson({ scope: teamScope }) }}
      onHideTeam={() => { hideTeam(); addToast('Team hidden. Start one any time from Connections.', 'info') }}
    />

  // This chat's context, cost and plan use sit at the very end, after Team and the tools strip (owner, 22 Nov).
  return <WorkspaceContextCard
    hideFooter
    endContent={!restrictedContext && ((!macElsewhere && reviewSessionId) || sshMachine || (onThisMac && expertMode)) ? <>
      {!macElsewhere && reviewSessionId && <ChatContextSection key={`${scope}:context:${reviewSessionId}`} sessionId={reviewSessionId} enabled={panelVisible} />}
      {sshMachine && <MachineStateSection key={sshMachine.id} connectionId={sshMachine.id} machineName={sshMachine.name} enabled={panelVisible} />}
      {/* This Mac's load, Expert mode only (#8617); the server hides it until its flag is on. */}
      {onThisMac && expertMode && <ThisMacSection enabled={panelVisible} />}
    </> : undefined}
    toolsContent={!restrictedContext ? <>
      {sshMachine ? <WorkContextBrowser detail="None on this machine" note="This agent has no browser. Your computer’s browser is not used." />
        : !onThisMac && !macElsewhere && browserRow && <WorkContextBrowser detail={browser.label} note={section('browser')?.detail} hint={browser.name} onClick={byId.has('browser') ? () => openID('browser') : undefined} />}
      <WorkContextToolsStrip items={toolStripItems} attentionNote={toolStripAttention} />
    </> : undefined}
    footerContent={!teamActive && teamMenu}
  >
    {teamActive && teamMenu && <div className="mb-2 border-b border-border pb-2">{teamMenu}</div>}
    {activitySection}
    {!restrictedContext && !macElsewhere && panelVisible && reviewSessionId && projectId && <AgentRunsSection key={`${scope}:runs:${reviewSessionId}`} session={reviewSessionId} projectId={projectId}
      agents={teamState.view?.agents} onlineAgents={teamState.view?.online_agents_v1 === true}
      onAsk={dashboardChatTarget ? message => { void sendWorkspacePaneMessageToChat({ ...dashboardChatTarget, message }).catch(() => addToast('Could not reach this agent. Open its chat and try again.', 'error')) } : undefined} />}
    {macElsewhere ? <div role="note" className="space-y-1.5 px-1 py-1 text-xs text-muted-foreground">
      <p>This project lives on your Mac. Its changes, connections and automations are set on your Mac.</p>
      <p>Artifacts work in projects on the server.</p>
    </div> : <>
      {changes}
      {/* Autopilot sits right under Git (owner, 21 Nov, #3476; always Autopilot, 12 Dec, #7269). */}
      {!restrictedContext && <ProjectActivityRows key={`${scope}:activity`} section={section('activity')} projectId={projectId} onAgent={activityAgent} onWatchers={() => openAutomation('conditions')} onOpenTask={id => openProjectTasksItem(projectId, id)} onOpenTasks={() => openCrewAccess(projectId, '', 'autopilot')} tasksStorageKey={getAccountScopedStorageKey(`agentworks.task-groups-folded:${projectId || workspacePath}`, user?.id ?? null)} hidden={activityHidden} onHide={() => { hideActivity(); addToast('Autopilot hidden. Set it up any time from Connections.', 'info') }}/>}
      {companyAppsOn && <CompanyAppsPanelRow companyApps={companyApps} onOpenConnections={() => showMenu('integrations')} onHidden={() => addToast('Organization hidden here. Its services stay in Connections.', 'info')} openKey={getAccountScopedStorageKey('agentworks.company-apps-panel-open', user?.id ?? null)}/>}
      {/* Run mode keeps its dashboard menu; builder mode uses the Artifacts icon in WorkContextToolsStrip (#5754). */}
      {byId.has('dashboard') && accessItems.length === 0 && (!restrictedContext || documents.length > 0) && <WorkspaceDashboardMenu key={`${scope}:dashboards`} documents={documents} createTarget={restrictedContext ? undefined : dashboardChatTarget} onSelect={path => {
        // A motion page always opens full width, like from the left menu (owner, 9 Dec).
        const motion = documents.find(document => document.path === path && document.motion)
        if (motion && projectId) { useProjectDashboardPage.getState().open({ projectId, workspace: workspacePath, path, title: motion.title, connection: remoteConnId }); return }
        const dashboard = byId.get('dashboard'); if (dashboard) open({ ...dashboard, reportPath: path })
      }}/>}
    </>}
    {error ? <div role="status" className="space-y-1 px-1 text-xs text-muted-foreground"><p>{error}</p><button type="button" onClick={refresh} className="inline-flex items-center gap-1 py-1 hover:text-foreground"><RefreshCw className="h-3 w-3"/>Retry</button></div> : null}
  </WorkspaceContextCard>
})
