import { BookOpen, Database, DollarSign, Files, Folder, Github, Globe, Laptop, LayoutDashboard, Link2, MessageSquareText, MonitorCog, Route, Zap, Settings, Sparkles, Terminal, UsersRound, Vault, type LucideIcon } from 'lucide-react'
import type { ProductPanel } from '../productPanels'
import type { WorkWorkspaceView } from './WorkWorkspacePane'
import { projectChannelSections, projectConnectionSections } from '../../components/workspace/WorkspaceProjectNavigation'
import { isLocalDeployment } from '../productSurfaceConfig'
import { isWorkIntegrationTabEnabled } from './workViewGating'
import { PROJECT_MENU_GROUPS } from '../../components/workspace/projectMenuGroups'
import { hasDesktopConnections, useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { remoteProjectConnection } from '../../utils/remoteSessions'
import { desktopLabels } from '../../utils/desktopPlatform'

export const CREW_MENU_GROUPS = PROJECT_MENU_GROUPS
export type CrewMenuGroup = typeof CREW_MENU_GROUPS[number]
export type CrewMenuItem = {
  id: string; label: string; icon: LucideIcon; group: CrewMenuGroup; subgroup?: string
  view?: WorkWorkspaceView; target?: string; reportPath?: string; external?: 'bullpen'
}

/** One inventory for the Crew menu and panel search. All old feature gates apply. */
export function crewProjectMenuItems({ panels, allowedProducts, enabledPanels, projectId, mainProjectId, isSSHProject: isSSHProjectOverride, hideMacOnly = false }: {
  panels: ProductPanel<WorkWorkspaceView>[]; allowedProducts?: string[] | null; enabledPanels?: Set<string>
  canShare?: boolean; projectId?: string; isSSHProject?: boolean; hideMacOnly?: boolean
  /** The project open in the left menu, when the chat runs in its copy on another server or machine (projectId). */
  mainProjectId?: string
}): CrewMenuItem[] {
  const has = (view: WorkWorkspaceView) => panels.some(item => item.id === view)
  const bots = !enabledPanels || enabledPanels.has('bots')
  const items: CrewMenuItem[] = []
  const add = (view: WorkWorkspaceView, group: CrewMenuGroup, label: string, icon: LucideIcon, target?: string, subgroup?: string) => {
    if (has(view)) items.push({ id: target ? `${view}:${target}` : view, view, group, label, icon, target, subgroup })
  }
  const remoteConnId = remoteProjectConnection(projectId)
  const isSSHProject = isSSHProjectOverride ?? Boolean(
    remoteConnId && useConnectedWorkStore.getState?.()?.connections?.some(entry => entry.id === remoteConnId && entry.kind === 'ssh'),
  )
  add('dashboard', 'Build', 'Artifacts', LayoutDashboard)
  add('workflow', 'Build', 'Workflow', Route)
  add('schedules', 'Build', 'Automations', Zap)
  if (!enabledPanels || enabledPanels.has('skills')) add('memory', 'Integrations', 'Skills', Sparkles, 'skills')
  add('files', 'Build', 'Files', Files)
  add('database', 'Build', 'Database', Database)
  // A project on an SSH machine runs there: it has no browser of its own, can't reach this Mac's
  // folders, and computer use would drive the machine, not this Mac (#6394), so those rows are left out.
  if (!isSSHProject) add('browser', 'Use', 'Browser', panels.find(item => item.id === 'browser')?.icon || Laptop)
  if (has('mcp')) {
    // Two rows for every Crew (owner, 11 Nov: the one Share row split): Team, the people who work on it with you, and
    // Online, how everyone else reaches it (Mac online, Online agents); your agents and actions are Team › Agents. Each opens its own page.
    add('mcp', 'Share', 'Team', UsersRound, 'team')
    // Remote Control turns on reaching a Mac or SSH machine project from your phone; an online server project is
    // already on the web, so the row shows for local Mac projects and connected SSH machines (#6369).
    const onThisMac = isLocalDeployment() && !remoteConnId
    // Like Team, it belongs to the main project whichever chat is open (owner, 9 Dec).
    const main = mainProjectId || projectId
    const remoteControl = main === projectId ? onThisMac || isSSHProject : isLocalDeployment() && !remoteProjectConnection(main)
    if (remoteControl) add('mcp', 'Share', 'Remote Control', Globe, 'online')
    add('mcp', 'Share', 'Artifacts', LayoutDashboard, 'artifacts')
    // The Slack bot row opens Connections → Slack bot on server projects (owner, 14 Nov).
    // Local Mac projects keep Slack as me only (owner, 25 Nov).
    for (const item of projectChannelSections(bots && !isLocalDeployment(), bots && onThisMac)) {
      add('mcp', item.id === 'slack' ? 'Integrations' : 'Use', item.id === 'slack' ? 'Slack bot' : item.label, item.icon, item.id === 'slack' ? 'slack-bot' : item.id, item.id === 'slack' ? undefined : 'Use from other apps')
    }
    for (const item of projectConnectionSections({ allowedProducts, workMode: true, enabledPanels, onOpen: () => {} })) {
      // Linked projects are retired: on a Mac, Folders on this Mac replaces the separate folders row.
      if (item.id === 'mcp:folders' && isLocalDeployment()) continue
      add('mcp', 'Integrations', item.id === 'mcp:folders' ? 'Folders' : item.label, item.icon, item.id.slice(4), item.subgroup)
    }
    if (!isSSHProject && !hideMacOnly && (hasDesktopConnections() || isLocalDeployment())) add('mcp', 'Integrations', `Folders on ${desktopLabels().thisComputer}`, Folder, 'mac-folders')
    add('mcp', 'Integrations', 'Linked projects', Link2, 'linked-projects')
    if (isWorkIntegrationTabEnabled('secrets', enabledPanels)) add('mcp', 'Integrations', 'GitHub', Github, 'github')
    if (isLocalDeployment() && !isSSHProject && !hideMacOnly) add('mcp', 'Integrations', 'Computer use', MonitorCog, 'computer-use')
    if (!enabledPanels || enabledPanels.has('bots')) add('mcp', 'Integrations', 'Slack', MessageSquareText, 'slack-account')
  }
  add('identity', 'Setup', 'Instructions & identity', Settings, 'general')
  if (!enabledPanels || enabledPanels.has('memory')) add('memory', 'Setup', 'Memory', BookOpen, 'memory')
  add('costs', 'Setup', 'Costs & usage', DollarSign)
  add('shell', 'Setup', 'Terminal', Terminal, undefined, 'Advanced')
  const integrationOrder = ['mcp:connected', 'mcp:available', 'mcp:secrets', 'mcp:github', 'mcp:gmail', 'mcp:slack-account', 'mcp:computer-use', 'mcp:brain', 'mcp:folders', 'mcp:mac-folders', 'mcp:linked-projects']
  return items.sort((a, b) => CREW_MENU_GROUPS.indexOf(a.group) - CREW_MENU_GROUPS.indexOf(b.group) || (a.group === 'Integrations' ? integrationOrder.indexOf(a.id) - integrationOrder.indexOf(b.id) : 0))
}

// Full menu groups are presentation only. Callers still use the same
// admitted inventory for search, opening items, and the compact menu.
export function crewFullMenuGroups(inventory: CrewMenuItem[]) {
  const groups: { title: string; items: CrewMenuItem[] }[] = [
    { title: 'Files & data', items: [] },
    { title: 'Automations', items: [] },
    { title: 'Connections', items: [] },
    { title: 'Team & access', items: [] },
    { title: 'Project settings', items: [] },
  ]
  const order = [
    ['mcp:artifacts', 'dashboard', 'files', 'database', 'shell'],
    ['workflow', 'schedules'],
    ['browser', 'mcp:connected', 'mcp:cli', 'mcp:gmail', 'mcp:github', 'mcp:slack-account', 'mcp:slack-bot', 'mcp:whatsapp', 'mcp:folders', 'mcp:mac-folders', 'mcp:computer-use', 'mcp:secrets', 'memory:skills'],
    ['mcp:team', 'mcp:online', 'mcp:linked-projects'],
    ['identity:general', 'identity:models', 'memory:memory', 'costs'],
  ]
  const hasSharedArtifacts = inventory.some(item => item.id === 'mcp:artifacts')
  for (const item of inventory) {
    if (item.id === 'dashboard' && hasSharedArtifacts) continue
    let group = order.findIndex(ids => ids.includes(item.id))
    if (group === -1) group = item.group === 'Integrations' ? 2 : 4
    groups[group].items.push(item)
  }
  for (const [index, group] of groups.entries()) {
    const ids = order[index]
    const rank = (item: CrewMenuItem) => ids.includes(item.id) ? ids.indexOf(item.id) : ids.length
    group.items.sort((a, b) => rank(a) - rank(b))
  }
  return groups.filter(group => group.items.length > 0)
}

export function crewMenuTarget(view: WorkWorkspaceView) {
  if (view === 'schedules') return 'workshop' as const
  if (view === 'memory' || view === 'identity' || view === 'mcp') return view
  return 'context' as const
}
