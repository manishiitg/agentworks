import type { ReactNode } from 'react'
import { CalendarClock, type LucideIcon } from 'lucide-react'
import type { DashboardChatTarget } from '../../components/workflow/DashboardEmptyState'
import { WorkspaceBrowserRow } from '../../components/workspace/WorkspaceBrowserRow'
import { WorkspaceContextCard, WorkspaceContextGroup as Group, WorkspaceContextRow as Row } from '../../components/workspace/WorkspaceContextCard'
import { WorkspaceDashboardMenu } from '../../components/workspace/WorkspaceDashboardMenu'
import { CompanyAppsConnections } from '../../components/integrations/CompanyAppsConnections'
import { crewFullMenuGroups, type CrewMenuItem } from './crewProjectMenu'
import type { CrewPanelRow } from './useCrewPanel'

export type WorkContextDocument = {
  id: string
  title: string
  path: string
  order: number
  motion?: boolean
  artifact?: boolean
}

export type WorkContextBrowserStatus = {
  connected: boolean
  name?: string
  label: string
}

export type WorkContextHiddenSetup = {
  id: string
  icon: LucideIcon
  title: string
  line: string
  action: string
  onClick: () => void
}

export type WorkContextMoreItem = {
  id: string
  label: string
  icon: LucideIcon
  detail?: string
  onClick: () => void
}

const projectSetupIds = new Set(['mcp:cli', 'mcp:mac-folders', 'mcp:linked-projects'])

export function WorkContextSubmenu({
  view,
  scope,
  workspacePath,
  inventory,
  integrations,
  apps,
  details,
  documents,
  browser,
  dashboardChatTarget,
  workflowMenuRow,
  setups = [],
  moreItems = [],
  developerToolsHidden = false,
  onOpenDeveloperToolsSettings,
  onOpen,
  onOpenAutomation,
  onBack,
}: {
  view: 'full' | 'integrations'
  scope: string
  workspacePath: string
  inventory: CrewMenuItem[]
  integrations: CrewMenuItem[]
  apps: CrewPanelRow[]
  details?: Record<string, string>
  documents: WorkContextDocument[]
  browser: WorkContextBrowserStatus
  dashboardChatTarget?: DashboardChatTarget
  workflowMenuRow: ReactNode
  setups?: WorkContextHiddenSetup[]
  moreItems?: WorkContextMoreItem[]
  developerToolsHidden?: boolean
  onOpenDeveloperToolsSettings?: () => void
  onOpen: (item: CrewMenuItem) => void
  onOpenAutomation: (target: string) => void
  onBack: () => void
}) {
  const renderItem = (item: CrewMenuItem) => {
    if (view === 'full' && item.id === 'workflow') return <div key={item.id}>{workflowMenuRow}</div>
    if (view === 'full' && item.id === 'schedules') return <div key={item.id}>
      <Row icon={CalendarClock} detail={details?.['schedules:schedules']} onClick={() => onOpenAutomation('schedules')}>Schedules</Row>
    </div>
    if (item.id === 'dashboard') return <WorkspaceDashboardMenu key={item.id} documents={documents} createTarget={dashboardChatTarget} onSelect={path => onOpen({ ...item, reportPath: path })}/>
    if (item.id === 'browser') return <WorkspaceBrowserRow key={item.id} status={browser} onClick={() => onOpen(item)}/>
    const connections = view === 'integrations' ? apps.filter(row => row.destination === item.id) : []
    const status = details?.[item.id]
    const color = connections.some(row => row.attention) ? 'text-warning' : connections.some(row => row.connected) ? 'text-success' : undefined
    return <Row key={item.id} icon={item.icon} hint={connections.length && item.id !== 'mcp:connected' ? connections.map(row => row.detail).join('\n') : undefined} detail={view === 'integrations' && status ? <span className={color}>{status}</span> : undefined} onClick={() => onOpen(item)}>{item.label}</Row>
  }

  const title = view === 'full' ? 'Full menu' : 'Connections'
  // Group only destinations already offered to this project.
  const projectSetup = integrations.filter(item => projectSetupIds.has(item.id))
  const hasIntegrationContent = integrations.length > 0 || setups.length > 0
  return <WorkspaceContextCard title={title} hideFooter={view === 'integrations'} toolsAtTop={view === 'full'} onBack={onBack}>
    {view === 'integrations' ? <div className="space-y-0.5">
      {integrations.filter(item => !projectSetupIds.has(item.id)).map(renderItem)}
      {integrations.some(item => item.id === 'mcp:connected') && <CompanyAppsConnections workspacePath={workspacePath} onOpenSetup={screen => { const item = inventory.find(entry => entry.id === screen) ?? integrations.find(entry => entry.id === screen); if (!item) return false; onOpen(item); return true }}/>}
      {projectSetup.length > 0 && <section aria-label="Project setup" className="mt-1.5 space-y-0.5 border-t border-border pt-1.5">
        <h3 className="px-2 py-1 text-xs font-medium text-muted-foreground">Project setup</h3>
        {projectSetup.map(renderItem)}
      </section>}
      {setups.length > 0 && <div className={`${integrations.length > 0 ? 'mt-1.5 border-t border-border pt-1.5 ' : ''}space-y-0.5`}>
        {setups.map(item => <Row key={item.id} icon={item.icon} hint={item.line} detail={<span className="font-medium text-primary">{item.action}</span>} onClick={item.onClick}>{item.title}</Row>)}
      </div>}
      {moreItems.length > 0 && <div className={`${hasIntegrationContent ? 'mt-1.5 border-t border-border pt-1.5 ' : ''}space-y-0.5`}>
        {moreItems.map(item => <Row key={item.id} icon={item.icon} detail={item.detail} onClick={item.onClick}>{item.label}</Row>)}
      </div>}
    </div> : crewFullMenuGroups(inventory).map(({ title, items }, index) =>
      <Group key={`${scope}:${title}`} title={title} count={items.length} collapsed defaultOpen={index === 0}>
        {items.map(renderItem)}
        {title === 'Files & data' && developerToolsHidden && (
          <p className="px-2 py-1.5 text-[11px] leading-snug text-muted-foreground" data-testid="full-menu-dev-tools-hint">
            Expert tools (Terminal, Git, Workflows, Database, MCPs) are hidden in Basic mode.{' '}
            {onOpenDeveloperToolsSettings && (
              <button
                type="button"
                onClick={onOpenDeveloperToolsSettings}
                className="font-medium text-primary underline-offset-2 hover:underline"
              >
                Turn on in Settings
              </button>
            )}
          </p>
        )}
      </Group>
    )}
  </WorkspaceContextCard>
}
