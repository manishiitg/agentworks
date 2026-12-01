import { Portal as TooltipPortal } from '@radix-ui/react-tooltip'
import { Bot, Cable, ChevronRight, Chrome, Github, Grid2X2, Link2, MessageCircle, Monitor, MonitorCog, Settings2, Slack, type LucideIcon } from 'lucide-react'
import type { CrewPanelRow } from '../../products/work/useCrewPanel'
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from '../ui/tooltip'
import { WorkspaceCompactGroup } from './WorkspaceCompactGroup'
import { WorkspaceContextRow } from './WorkspaceContextCard'
import { TID } from '../../testids'

export function ConnectionIcon({ icon: Icon, hint, count, onClick }: {
  icon: LucideIcon; hint: string; count?: number; onClick: () => void
}) {
  return <Tooltip><TooltipTrigger asChild>
    <button type="button" aria-label={hint} onClick={onClick} className="relative flex h-6 min-w-6 shrink-0 items-center justify-center gap-0.5 rounded-full border border-border/60 bg-muted px-1.5 text-muted-foreground hover:z-10 hover:bg-accent hover:text-foreground focus-visible:z-10 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring dark:bg-zinc-800 dark:hover:bg-zinc-700">
      <Icon aria-hidden="true" className="h-3 w-3"/>
      {count !== undefined && <span className="text-[10px]">{count}</span>}
    </button>
  </TooltipTrigger><TooltipPortal><TooltipContent className="max-w-72 break-words">{hint}</TooltipContent></TooltipPortal></Tooltip>
}
export function WorkspaceConnectionsMenu({ browser, details, browserAllowed, mcpAllowed, apps, loading, unavailable, onOpen, onManage, setups = [] }: {
  browser: { connected: boolean; label: string; name?: string }; details: Record<string, string>; browserAllowed: boolean; mcpAllowed: boolean
  apps: CrewPanelRow[]; loading: boolean; unavailable: boolean; onOpen: (destination: string) => void; onManage?: () => void
  /** Features hidden from the panel before they are set up (#3780): one row each with its set-up action. */
  setups?: { id: string; icon: LucideIcon; title: string; line: string; action: string; onClick: () => void; onShow?: () => void }[]
}) {
  const mcps = apps.filter(item => item.destination === 'mcp:connected')
  const connectedMcps = mcps.filter(item => item.connected)
  const accounts = apps.filter(item => item.destination !== 'mcp:connected')
  const attention = mcps.filter(item => item.attention).length
  const mcpDetail = unavailable ? 'Unavailable' : loading ? 'Checking…' : details['mcp:connected']
  const mcpHint = `MCPs · ${mcpDetail}`
  const browserHint = `Browser · ${browser.name ? `${browser.name} · ` : ''}${browser.label}`
  const browserIcon = browser.name?.toLowerCase().includes('chrome') ? Chrome : Monitor
  const labelFor = (item: CrewPanelRow) => item.destination === 'mcp:slack-bot' ? 'Slack bot' : item.label
  const iconFor = (item: CrewPanelRow) => item.destination === 'mcp:computer-use' ? MonitorCog : item.destination === 'mcp:github' ? Github : item.destination === 'mcp:gmail' ? Grid2X2 : item.destination === 'mcp:slack-bot' ? Bot : item.destination === 'mcp:whatsapp' ? MessageCircle : item.destination === 'mcp:linked-projects' ? Link2 : Slack
  if (!browserAllowed && !mcpAllowed && !accounts.length && !onManage && !setups.length) return null
  return <TooltipProvider delayDuration={200}><WorkspaceCompactGroup title="Connections" icon={Cable} testId={TID.CONTEXT_CONNECTIONS} preview={<div className="isolate flex -space-x-1.5">
    {browserAllowed && browser.connected && <ConnectionIcon icon={browserIcon} hint={browserHint} onClick={() => onOpen('browser')}/>}
    {accounts.filter(item => item.connected).map(item => <ConnectionIcon key={item.id} icon={iconFor(item)} hint={`${labelFor(item)} · ${item.detail}`} onClick={() => onOpen(item.destination!)}/>)}
    {mcpAllowed && !loading && !unavailable && connectedMcps.length > 0 && <ConnectionIcon icon={Cable} hint={mcpHint} count={connectedMcps.length} onClick={() => onOpen('mcp:connected')}/>}
  </div>}>
    {browserAllowed && <WorkspaceContextRow icon={browserIcon} hint={browserHint} detail={browser.name || browser.label} attention={!browser.connected && browser.label !== 'Checking…'} onClick={() => onOpen('browser')}>Browser</WorkspaceContextRow>}
    {accounts.map(item => <WorkspaceContextRow key={item.id} icon={iconFor(item)} hint={`${labelFor(item)} · ${item.detail}`} detail={item.detail} attention={item.attention} onClick={() => onOpen(item.destination!)}>{labelFor(item)}</WorkspaceContextRow>)}
    {mcpAllowed && <WorkspaceContextRow icon={Cable} hint={mcpHint} detail={mcpDetail} attention={attention > 0 || unavailable} onClick={() => onOpen('mcp:connected')}>MCPs</WorkspaceContextRow>}
    {setups.map(item => {
      const row = <WorkspaceContextRow key={item.id} icon={item.icon} hint={item.line} detail={<span className="font-medium text-primary">{item.action}</span>} onClick={item.onClick}>{item.title}</WorkspaceContextRow>
      // A row hidden from the side menu (#4486) can go back there with Show.
      return item.onShow ? <div key={item.id} className="flex items-center gap-1"><div className="min-w-0 flex-1">{row}</div><button type="button" onClick={item.onShow} title={`Show ${item.title} in the side menu again`} className="shrink-0 rounded px-1.5 py-0.5 text-[10px] text-muted-foreground hover:bg-background/40 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">Show</button></div> : row
    })}
    {onManage && <WorkspaceContextRow icon={Settings2} detail={<ChevronRight aria-hidden="true" className="h-3 w-3" />} onClick={onManage}>Manage integrations</WorkspaceContextRow>}
  </WorkspaceCompactGroup></TooltipProvider>
}
