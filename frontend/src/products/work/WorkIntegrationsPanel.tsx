import { CrewSlackSettings } from './CrewSlackSettings'
import { YourComputerPanel } from './YourComputerPanel'
import { useEffect, useState } from 'react'
import { Server } from 'lucide-react'
import { useWorkspaceViewTarget } from '../../hooks/useWorkspaceViewTarget'
import { ProjectIntegrationPanel, INTEGRATION_LABELS, type IntegrationSection } from '../../components/integrations/ProjectIntegrationPanel'
import { CodeLocalFilesSettings } from './CodeFilesPanel'
import { useChatStore } from '../../stores/useChatStore'
import { ProjectKnowledgebasePanel } from '../../components/workflow/ProjectKnowledgebasePanel'
import SlackAccountsPanel from '../../components/integrations/SlackAccountsPanel'
import { openCrewAccess, type CrewAccessSection, type CrewTeamSection } from './MacSharedAgents'
import { ProjectMcpSetupPanel } from '../../components/integrations/ProjectMcpSetupPanel'
import WorkflowBotsPanel from '../../components/workflow/WorkflowBotsPanel'
import { WorkspaceViewHeader } from '../../components/workflow/WorkspaceViewHeader'
import { WorkFoldersSection } from './WorkIdentityPanel'
import { useWorkspacePanelChatDraft } from '../../components/workspace/WorkspacePanelNavigation'
import { ProjectAgentBridgePanel } from '../../components/workspace/ProjectAgentBridgePanel'
import { useProjectProduct } from './projectProduct'
import { isWorkIntegrationTabEnabled } from './workViewGating'
import { useAuthStore } from '../../stores/useAuthStore'
import { integrationProductAvailable } from '../../components/integrations/integrationSections'
import { isLocalDeployment } from '../productSurfaceConfig'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { remoteProjectConnection } from '../../utils/remoteSessions'
import { ComputerUsePanel } from './ComputerUsePanel'
import { WorkLinkedProjectsPanel } from './WorkLinkedProjectsPanel'
import { desktopLabels, desktopPlatform } from '../../utils/desktopPlatform'

export type WorkIntegrationTab = 'apps' | 'brain' | 'folders' | 'mac-folders' | 'linked-projects' | 'slack-bot' | 'slack' | 'whatsapp' | 'cli' | 'access' | 'computer-use' | 'message-agents'

const ACCESS_OPEN_TARGETS: Record<string, { section: CrewAccessSection; teamSection?: CrewTeamSection }> = {
  team: { section: 'team' },
  online: { section: 'mac' },
  agents: { section: 'team', teamSection: 'agents' },
  dashboards: { section: 'artifacts' },
  artifacts: { section: 'artifacts' },
  tasks: { section: 'tasks' },
  autopilot: { section: 'autopilot' },
}

export function WorkIntegrationsPanel({ accessLoading = false, onAppsSaved, canEdit = false, workspacePath, projectId, projectTitle, tabId, enabledPanels, onAsk, onAccessPage, onFullScreen, onBack }: {
  /** Told whether the Access page is showing (it has its own back arrow and tabs, so the pane hides its title). */
  onAccessPage?: (access: boolean) => void
  /** Told whether the active Access section should take full workspace width (Team Hub / Tasks / Artifacts, not Remote Control). */
  onFullScreen?: (full: boolean) => void
  onBack?: () => void
  accessLoading?: boolean
  onAppsSaved?: () => void
  canEdit?: boolean; workspacePath: string; projectId: string; projectTitle: string
  tabId: string; enabledPanels?: Set<string>
  onAsk: (message: string) => Promise<void>
}) {
  const draft = useWorkspacePanelChatDraft(tabId)
  const product = useProjectProduct()
  const allowedProducts = useAuthStore(state => state.user?.allowed_products)
  const [tab, setTab] = useState<WorkIntegrationTab>('apps')
  const [integrationSection, setIntegrationSection] = useState<IntegrationSection>('connected')
  const sessionId = useChatStore(state => state.chatTabs[tabId]?.sessionId ?? undefined)
  const remoteConnId = remoteProjectConnection(projectId)
  const isSSHProject = useConnectedWorkStore(state => Boolean(
    remoteConnId && state.connections?.some(entry => entry.id === remoteConnId && entry.kind === 'ssh'),
  ))
  const serverMacConnection = remoteConnId && !isSSHProject ? remoteConnId : undefined
  const isLocalMacProject = isLocalDeployment() && !serverMacConnection && !isSSHProject && desktopPlatform() === 'darwin'
  useWorkspaceViewTarget('mcp', target => {
    // Sharing, where it lives (or laptop access) and connected agents are one Access page (owner, 3 Nov); old names open it.
    // Slack bot stays in Connections, not Online (owner, 14 Nov).
    // Artifacts is its own page; the former dashboards target redirects here (owner, 14 Nov).
    // Team and Online (owner, 11 Nov) are the same page, each opened at its own tabs.
    const local = isLocalDeployment()
    const next = ['team', 'online', 'share', 'computer', 'laptop', 'sync', 'agents', 'dashboards', 'artifacts'].includes(target) ? 'access' : target === 'slack-bot' && local ? 'slack-account' : target === 'folders' && local ? 'mac-folders' : target
    // Local macOS projects no longer show Folders on this Mac (#7526); redirect legacy targets cleanly to Apps.
    if (isLocalMacProject && (next === 'mac-folders' || next === 'folders')) {
      setTab('apps')
      setIntegrationSection('connected')
      return
    }
    if (next === 'computer-use' && (!canEdit || !local)) return
    if (!isWorkIntegrationTabEnabled(next === 'github' ? 'secrets' : next, enabledPanels) || next === 'brain' && !integrationProductAvailable('knowledgebase', allowedProducts)) return
    if (['connected', 'available', 'secrets', 'gmail', 'slack-account', 'github'].includes(next)) { setTab('apps'); setIntegrationSection(next as IntegrationSection); return }
    if (next === 'message-agents' && !integrationProductAvailable('bullpen', allowedProducts)) return
    const accessTarget = ACCESS_OPEN_TARGETS[target]
    if (accessTarget) openCrewAccess(projectId, '', accessTarget.section, accessTarget.teamSection)
    if (['apps', 'brain', 'folders', 'mac-folders', 'linked-projects', 'slack-bot', 'slack', 'whatsapp', 'cli', 'access', 'computer-use', 'message-agents'].includes(next)) setTab(next as WorkIntegrationTab)
  })
  useEffect(() => { onAccessPage?.(tab === 'access'); return () => onAccessPage?.(false) }, [tab, onAccessPage])
  useEffect(() => { if (tab !== 'access') onFullScreen?.(false); return () => onFullScreen?.(false) }, [tab, onFullScreen])
  const labels: Record<WorkIntegrationTab, string> = { apps: INTEGRATION_LABELS[integrationSection], brain: 'Brain', folders: 'Folders', 'mac-folders': `Folders on ${desktopLabels().thisComputer}`, 'linked-projects': 'Linked projects', 'slack-bot': 'Slack bot', slack: 'Use Slack as me', whatsapp: 'WhatsApp', cli: 'MCP access', access: 'Share', 'computer-use': 'Computer use', 'message-agents': 'Message other agents' }
  if (accessLoading) return <p role="status" className="p-4 text-sm text-muted-foreground">Loading project access…</p>
  return <div className="flex h-full min-h-0 flex-col bg-background">
    {/* The Access page opens straight on its tabs, without a title row (owner, 4 Nov). */}
    {tab !== 'access' && <WorkspaceViewHeader icon={Server} title={labels[tab]} />}
    <div data-ui-view-section={tab === 'apps' ? integrationSection : tab} className={`min-h-0 flex-1 overflow-y-auto ${tab === 'access' ? '' : 'p-4'}`}>
      <>
        {/* One Access page in the Mac app and on the website (owner, 5 Nov); the server's reply decides its rows. */}
        {tab === 'access' && <div><YourComputerPanel projectId={projectId} sessionId={sessionId} workspacePath={workspacePath} onFullScreen={onFullScreen} onBack={onBack} /></div>}
        {tab === 'computer-use' && canEdit && isLocalDeployment() && <ComputerUsePanel projectId={projectId} />}
        {tab === 'apps' && <ProjectIntegrationPanel github workspacePath={workspacePath} tabId={tabId} placeNoun="Project" section={integrationSection} canEdit={canEdit} onAsk={draft} onAppsSaved={onAppsSaved} onSecretSelectionSaved={onAppsSaved} laptop={<CodeLocalFilesSettings sessionId={sessionId} />} />}
        {tab === 'brain' && <ProjectKnowledgebasePanel workspacePath={workspacePath} />}
        {tab === 'folders' && <WorkFoldersSection onOpenComputer={canEdit ? () => setTab('access') : undefined} workspacePath={workspacePath} />}
        {/* Online/server projects use CodeLocalFilesSettings ("Your computer"); local Linux uses WorkFoldersSection
            (Landlock). Local macOS projects omit Folders on this Mac since there is no Mac OS sandbox (#7526). */}
        {tab === 'mac-folders' && (isLocalDeployment() && serverMacConnection
          ? <CodeLocalFilesSettings sessionId={sessionId} thisMac={serverMacConnection} />
          : isLocalDeployment() && !isSSHProject && !isLocalMacProject
          ? <WorkFoldersSection workspacePath={workspacePath} />
          : !isLocalDeployment() && !isSSHProject
          ? <CodeLocalFilesSettings sessionId={sessionId} />
          : null)}
        {tab === 'linked-projects' && <WorkLinkedProjectsPanel projectId={projectId} canEdit={canEdit} />}
        {tab === 'message-agents' && <ProjectAgentBridgePanel target={`workspace:${product.profileId}:${projectId}`} tabId={tabId} onAsk={draft} view="others" />}
        {tab === 'cli' && <ProjectMcpSetupPanel workspacePath={workspacePath} />}
        {/* Bot setup (server projects only) and personal Slack accounts keep their existing Connections entries. */}
        {tab === 'slack-bot' && !isLocalDeployment() && <CrewSlackSettings projectId={projectId} workspacePath={workspacePath} />}
        {tab === 'slack' && <SlackAccountsPanel workspacePath={workspacePath} noun="Project" tabId={tabId} />}
        {tab === 'whatsapp' && <WorkflowBotsPanel workspacePath={workspacePath} fixedChannel="whatsapp" scopeNoun="project" onAsk={onAsk} target={{ profileId: product.profileId, conversationKey: projectId, label: projectTitle }} />}
      </>
    </div>
  </div>
}
