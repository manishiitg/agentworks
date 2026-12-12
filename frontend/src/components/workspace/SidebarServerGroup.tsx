import { SharedPeopleIcon } from './SharedPeopleIcon'
import { PinnedCrewOrderMenu, type SectionMenuOption } from './PinnedCrewOrderMenu'
import { ServerIdentityIcon } from './ServerIdentityIcon'
import { openConnectedServers } from './ConnectedServersMenuItem'
import { openProductWorkspace } from '../../utils/productWorkspaceNavigation'
import { openAppProduct } from '../../utils/appNavigation'
import { unregisterRemoteProject } from '../../utils/remoteSessions'
import { ChevronRight, Cloud, Folder, FolderOpen, LayoutDashboard, Laptop, Plus, Server } from 'lucide-react'
import { ProductSurfaceIcon } from '../ProductSurfaceIcon'
import { EntityIdentityIcon } from '../ui/EntityIdentityIcon'
import { TID } from '../../testids'
import { sidebarSelectedRowClass } from './sidebarAgentLayout'

export function SidebarProjectRow({ id, name, kind, icon, selected, location, remote, remoteKind, serverLine, serverColor, serverId, mode, shared_line, stateLine, offline, onMac, machineKind, machineName, shared_agents, showLocation, showIcon = true, pinned, onTogglePin, onOpen, onPrefetch, activityLabel, activityTitle, agentsExpanded, onToggleAgents, onMoveUp, onMoveDown, onNewAgent, onAddTerminalTab, onAddPreviewTab, onImportLocalChat, onDiscoverSkills, onSettings, onDeleteProject, onRemoveOnlineCopy, owned_by_caller, sections, currentSectionId, onMoveToSection, onCreateSectionForProject, draggableProjectKey }: { id?: string; onNewAgent?: () => void; onAddTerminalTab?: () => void; onAddPreviewTab?: () => void; onImportLocalChat?: () => void; onDiscoverSkills?: () => void; onSettings?: () => void; onDeleteProject?: () => void; onRemoveOnlineCopy?: () => void; activityTitle?: string; shared_line?: string; onMoveUp?: () => void; onMoveDown?: () => void; agentsExpanded?: boolean; onToggleAgents?: () => void; activityLabel?: string; showLocation?: boolean; showIcon?: boolean; pinned?: boolean; onTogglePin?: () => void; where?: 'mac' | 'web'; shared_agents?: number; name: string; kind: 'crew' | 'goal'; icon?: string; selected?: boolean; location?: string; remote?: boolean; remoteKind?: string; serverLine?: string; serverColor?: string; serverId?: string; mode?: 'builder' | 'run'; owned_by_caller?: boolean; owner_name?: string; stateLine?: string; offline?: boolean; onMac?: 'on' | 'off'; machineKind?: string; machineName?: string; onOpen: () => void; onPrefetch?: () => void; sections?: readonly SectionMenuOption[]; currentSectionId?: string | null; onMoveToSection?: (sectionId: string | null) => void; onCreateSectionForProject?: () => void; draggableProjectKey?: string }) {
  const highlight = selected && agentsExpanded !== true
  // The open project is a heading over its agents (left menu v2, PLAT-746): its name, how many agents, and the fold
  // caret; clicking it folds or unfolds them (the project is already open).
  const heading = !!selected && !!onToggleAgents
  const sharedDashboard = kind === 'crew' && mode === 'run'
  // A shared Crew shows a small people icon; whose it is (as the server words it) shows on hover (owner, 10 Nov).
  const subline = stateLine
  const label = sharedDashboard ? 'Shared artifact' : kind === 'crew' ? 'Project' : 'Goal'
  // Name the machine kind accurately: Linux SSH machines never say "Mac" (#6402, #7236).
  const isLinuxRelay = machineKind === 'linux'
  const macHome = isLinuxRelay
    ? (machineName ? `On ${machineName}` : 'On remote machine')
    : owned_by_caller === false ? 'On their Mac' : 'On your Mac'
  const offlineSuffix = isLinuxRelay ? (machineName ? `${machineName} off` : 'Offline') : 'Mac off'
  const isShared = Boolean(shared_line || shared_agents)
  return <div data-theme-row="project" draggable={Boolean(draggableProjectKey)} onDragStart={draggableProjectKey ? event => { event.dataTransfer.setData('text/x-agentworks-project', draggableProjectKey); event.dataTransfer.effectAllowed = 'move' } : undefined} className={`group/crew flex ${subline ? 'min-h-11 py-1' : 'h-6 max-md:h-9'} w-full items-center rounded-md ${offline ? 'opacity-60' : ''} ${highlight ? sidebarSelectedRowClass : selected ? 'text-foreground hover:bg-muted' : agentsExpanded ? 'text-foreground/65 hover:bg-muted hover:text-foreground' : 'text-muted-foreground/85 hover:bg-muted hover:text-foreground'}`}>
    <button type="button" data-testid={TID.SIDEBAR_PROJECT} data-id={id} data-shared={isShared ? 'true' : undefined} data-selected={selected ? 'true' : undefined} title={`${label} · ${name}${shared_line ? ` · ${shared_line}` : ''}${location ? ` · ${location}` : ''}`} aria-label={`${name} · ${label}${location ? ` · ${location}` : ''}`} aria-current={selected ? 'page' : undefined} aria-expanded={heading ? agentsExpanded : undefined} onClick={heading ? onToggleAgents : onOpen} onPointerEnter={!selected ? onPrefetch : undefined} onPointerDown={!selected ? onPrefetch : undefined}
      className={`flex h-full min-w-0 ${onToggleAgents ? 'pl-2 pr-0.5' : 'flex-1 px-2'} items-center gap-1.5 rounded-md text-left focus:outline-none focus-visible:ring-2 focus-visible:ring-ring`}>
      {showIcon && <span className="flex h-3.5 w-3.5 shrink-0 items-center justify-center"><EntityIdentityIcon icon={icon} label={name} className="h-3.5 w-3.5 text-[10px]" fallback={sharedDashboard ? <LayoutDashboard className="h-3.5 w-3.5" aria-hidden="true" /> : kind === 'crew' ? (agentsExpanded ? <FolderOpen className={`h-3 w-3 ${selected ? 'text-foreground/85' : 'text-muted-foreground/70'}`} aria-hidden="true" /> : <Folder className={`h-3 w-3 ${selected ? 'text-foreground/85' : 'text-muted-foreground/70'}`} aria-hidden="true" />) : <ProductSurfaceIcon surface="agentworks" className="h-3.5 w-3.5" />} /></span>}
      <span className="min-w-0 flex-1"><span className={`flex min-w-0 items-center gap-1.5 text-[11.5px] leading-4 ${selected ? 'font-semibold' : 'font-medium'} tracking-[0.01em]`}><span className="truncate">{name}</span>{serverLine && (remoteKind === 'ssh' && location ? <span title={serverLine} aria-label={serverLine} className="inline-flex max-w-24 shrink-0 items-center gap-0.5 rounded bg-muted px-1 py-0.5 text-[10px] font-medium leading-none text-muted-foreground">{serverColor && <span className="h-1.5 w-1.5 shrink-0 rounded-full" style={{ backgroundColor: serverColor }} aria-hidden="true" />}<Server className="h-2.5 w-2.5 shrink-0" aria-hidden="true" /><span className="truncate">{location}</span></span> : <span role="img" aria-label={serverLine} title={serverLine} className="inline-flex shrink-0 text-primary/80">{remoteKind === 'ssh' ? <Server className="h-3 w-3" aria-hidden="true" /> : <Cloud className="h-3 w-3" aria-hidden="true" />}</span>)}{shared_line && !heading && <SharedPeopleIcon sharedLine={shared_line} people={[]} />}</span>{subline && <span className="block truncate text-[11px] leading-4 text-muted-foreground">{subline}</span>}</span>
    </button>
    {/* The fold caret sits right beside the project name so it doesn't float off on the far right edge. */}
    {onToggleAgents && <>
      <button type="button" data-testid={TID.SIDEBAR_PROJECT_TOGGLE} data-id={id} aria-label={`${agentsExpanded ? 'Hide' : 'Show'} agents for ${name}`} aria-expanded={agentsExpanded} title={agentsExpanded ? 'Hide agents' : 'Show agents'} onClick={onToggleAgents}
        className="flex h-5 w-5 shrink-0 items-center justify-center rounded text-muted-foreground/75 hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
        <ChevronRight className={`h-3 w-3 transition-transform ${agentsExpanded ? 'rotate-90' : ''}`} aria-hidden="true" />
      </button>
      <div aria-hidden="true" onClick={heading ? onToggleAgents : onOpen} onPointerEnter={!selected ? onPrefetch : undefined} onPointerDown={!selected ? onPrefetch : undefined} className="min-w-0 flex-1 cursor-pointer self-stretch" />
    </>}
    {/* A folded project's own work, as one dot like its agents' (working pulses gently). */}
    {activityLabel === 'Running' ? <span role="img" data-theme-agent-state="running" title={activityTitle || 'Working'} aria-label={activityTitle || 'Working'} className="mr-2 h-2 w-2 shrink-0 rounded-full bg-info motion-safe:animate-pulse" />
      : activityLabel ? <span role="status" data-theme-agent-state="waiting" title={activityLabel} aria-label={activityLabel} className="mr-2 h-2 w-2 shrink-0 rounded-full bg-[hsl(var(--warning))]" /> : null}
    {/* A Crew that lives on its owner's Mac (the server's row says so): a laptop with the Mac's on/off dot. */}
    {shared_agents ? <span title={`${shared_agents} ${shared_agents === 1 ? 'agent' : 'agents'} others can message`} className="mr-1.5 shrink-0 rounded-full bg-muted px-1.5 text-[10px] leading-4 text-muted-foreground">{shared_agents} shared</span> : null}
    {agentsExpanded !== true && onMac && <span title={onMac === 'on' ? macHome : `${macHome} · ${offlineSuffix}`} aria-label={onMac === 'on' ? macHome : `${macHome}, ${offlineSuffix}`} className="relative mr-2 inline-flex shrink-0 text-muted-foreground">
      {isLinuxRelay ? <Server className="h-3.5 w-3.5" aria-hidden="true" /> : <Laptop className="h-3.5 w-3.5" aria-hidden="true" />}
      <span aria-hidden="true" className={`absolute -bottom-0.5 -right-0.5 h-1.5 w-1.5 rounded-full ring-1 ring-background ${onMac === 'on' ? 'bg-emerald-500' : 'bg-muted-foreground'}`} />
    </span>}
    {/* Row actions show on hover, open Crew included (owner, 10 Nov). */}
    {(onMoveUp || onMoveDown || onNewAgent || onAddTerminalTab || onAddPreviewTab || onImportLocalChat || onDiscoverSkills || onSettings || onDeleteProject || onRemoveOnlineCopy || onTogglePin || onMoveToSection || onCreateSectionForProject) && <PinnedCrewOrderMenu projectId={id} name={name} pinned={pinned} onTogglePin={onTogglePin} onMoveUp={onMoveUp} onMoveDown={onMoveDown} onNewAgent={onNewAgent} onAddTerminalTab={onAddTerminalTab} onAddPreviewTab={onAddPreviewTab} onImportLocalChat={onImportLocalChat} onDiscoverSkills={onDiscoverSkills} onSettings={onSettings} onDeleteProject={onDeleteProject} onRemoveOnlineCopy={onRemoveOnlineCopy} sections={sections} currentSectionId={currentSectionId} onMoveToSection={onMoveToSection} onCreateSectionForProject={onCreateSectionForProject} />}
    {/* Simple + icon in the left menu for New agent (#7274): visible on the open project, hover/focus on others. */}
    {onNewAgent && <button type="button" data-testid={TID.AGENT_NEW} data-id={id} aria-label={`New agent in ${name}`} title="New agent" onClick={onNewAgent}
      className={`mr-1 flex h-6 w-6 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring max-md:h-8 max-md:w-7 ${selected ? '' : 'md:opacity-0 md:group-hover/crew:opacity-100 md:group-focus-within/crew:opacity-100'}`}>
      <Plus aria-hidden="true" className="h-3.5 w-3.5" />
    </button>}
    {!showLocation && remote && serverId && <button type="button" aria-label={`Server: ${location || 'Connected server'}`} title={location || 'Connected server'}
      onClick={() => openConnectedServers('', serverId)} className="mr-1 flex h-6 w-6 shrink-0 items-center justify-center rounded-md hover:bg-foreground/5 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
      <ServerIdentityIcon connectionId={serverId} hidden className={`h-3 w-3 ${serverColor || 'text-slate-500/75 dark:text-slate-400/75'}`} />
    </button>}
  </div>
}

/** Reopen the workspace even when an overlay kept its project URL unchanged. */
export function openSidebarProject(kind: 'crew' | 'goal', id: string) {
  const surface = kind === 'crew' ? 'work' : 'agentworks'
  unregisterRemoteProject(id)
  window.dispatchEvent(new Event('close-app-sidebar'))
  openProductWorkspace(surface)
  openAppProduct({ surface, id })
}
