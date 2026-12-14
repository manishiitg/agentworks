import { useState } from 'react'
import { Sparkle } from 'lucide-react'
import { useCatchUpActivity } from './useCatchUpActivity'
import { useTeamSetupsList } from './useTeamSetupsList'
import { teamCanReadChat } from './catchUpDraft'
import { CatchUpSheet } from './CatchUpSheet'
import { FolderSync, Globe, LayoutDashboard, Link2, TriangleAlert, Users, type LucideIcon } from 'lucide-react'
import { PendingAgentForks } from '../../components/chat/PendingAgentForks'
import { SetupPrompt } from '../../components/workspace/SetupPrompt'
import { WorkspaceContextRow as Row } from '../../components/workspace/WorkspaceContextCard'
import { CrewTeamPanel } from './CrewTeamPanel'
import { openCrewAccess } from './MacSharedAgents'
import type { TeamPanelView } from './TeamPanel'
import { TeamTab } from './TeamTab'
import { TeamPanelHeader } from './TeamPanelHeader'
import type { CrewMenuItem } from './crewProjectMenu'
import type { TeamTabState } from './teamApi'
import type { CrewPanelAccess } from './useCrewPanel'
import type { CrewAccessLine } from './YourComputerPanel'
import { TID } from '../../testids'

export const TEAM_SETUP_LINE = 'Work with teammates and their agents'

const lineIcon: Record<CrewAccessLine['kind'], LucideIcon> = {
  mac: Globe,
  team: Users,
  team_live: Users,
  in_team: Users,
  dashboard: LayoutDashboard,
  public: Link2,
  folder: FolderSync,
  clash: TriangleAlert,
  share: Link2,
}

const lineButton = 'flex w-full items-start gap-2 rounded-md px-1.5 py-1 text-left text-[11px] hover:bg-background/40 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'

export function crewTeamTitle(accessTree: CrewAccessLine[], item: CrewMenuItem): string {
  return accessTree.find(line => line.kind === 'team')?.title || item.label
}

// Only mounted instead of the tab body, never polling alongside it.
function FoldedTeamHints({state, projectId, expand}: {state: TeamTabState; projectId: string; expand: () => void}) {
  const { fresh } = useCatchUpActivity(state.view, state.target)
  const { data } = useTeamSetupsList(state.target, projectId, !!state.view?.team.on && !state.error)
  const count = data?.to_do ?? 0
  if (!fresh && !count) return null
  return <button type="button" onClick={expand} className="inline-flex items-center gap-1.5 rounded px-1 py-1 text-[11px] font-medium hover:bg-muted">
    {fresh && <span title="New shared work from teammates"><Sparkle role="img" aria-label="New shared work from teammates" fill="currentColor" className="h-2.5 w-2.5 text-success" /></span>}
    {count > 0 && <span className="text-primary">Setup {count}</span>}
  </button>
}

export function WorkContextAccessFooter({
  projectId,
  scope,
  access,
  accessItems,
  teamState,
  selectedPerson,
  showTeam,
  needsCount,
  noTeamYet,
  teamHidden,
  workspacePath,
  inline = false,
  onOpen,
  onPlugins,
  onSelectPerson,
  onToggleTeamCollapsed,
  onOpenTeamPane,
  onHideTeam,
}: {
  projectId: string
  scope: string
  access?: CrewPanelAccess
  accessItems: CrewMenuItem[]
  teamState: TeamTabState
  selectedPerson?: string
  showTeam: boolean
  needsCount: number
  noTeamYet: boolean
  teamHidden: boolean
  workspacePath?: string
  inline?: boolean
  onOpen: (item: CrewMenuItem) => void
  onPlugins?: () => void
  onSelectPerson: (id?: string) => void
  onToggleTeamCollapsed: () => void
  onOpenTeamPane: (view: TeamPanelView, agent?: string) => void
  onHideTeam: () => void
}) {
  // Remote Control and Artifacts live in WorkContextToolsStrip (#5754); this footer owns Team rows.
  const [catchUp, setCatchUp] = useState<{ users?: string[] } | null>(null)
  const visibleItems = accessItems.filter(item => item.id !== 'mcp:online' && item.id !== 'mcp:artifacts')
  if (visibleItems.length === 0) return null

  const accessTree = access?.tree || []
  const teamLines = accessTree.filter(line => line.group === 'team' && line.kind !== 'team' && line.kind !== 'team_live')

  // Each line opens the Access page (WorkSurface listens) at its tab, or at Sync (TeamSyncPanel scrolls to it).
  const openLine = (line: CrewAccessLine) => {
    // The dashboard line (owner, 6 Nov) opens the Artifacts page, where the server lists them, or says
    // there are none and offers its Ask.
    if (line.kind === 'team_live') { openCrewAccess(projectId, '', 'team', 'agents'); return }
    // A server project's Dashboard line (#4545) opens the Artifacts page, whose Share sets who can open the dashboard
    // (Team, Specific people, Whole company or Anyone with the link).
    if (line.kind === 'share') { openCrewAccess(projectId, '', 'artifacts'); return }
    if (line.kind === 'dashboard') { openCrewAccess(projectId, '', 'artifacts'); return }
    if (line.kind === 'folder' || line.kind === 'clash') openCrewAccess(projectId, '', 'team', 'sync')
    else openCrewAccess(projectId, '', line.kind === 'mac' || line.kind === 'public' ? 'mac' : 'team')
  }

  // Team things sit under Access as its sub-list (owner, 5 Nov: "put inside access only like a sub menu"): the shared
  // folder's line, then who asked; each opens Access at its place.
  const renderTreeLines = (lines: CrewAccessLine[]) => lines.map((line, index) => {
    const Icon = lineIcon[line.kind] || Globe
    return <div key={`${line.kind}:${index}`} role="listitem">
      <button type="button" onClick={() => openLine(line)} className={lineButton}>
        {line.kind === 'team_live' ? <span aria-hidden="true" className={`mt-1 h-1.5 w-1.5 shrink-0 rounded-full ${line.tag === 'waiting' ? 'bg-warning' : line.tag === 'decision' ? 'rotate-45 rounded-none bg-primary' : line.tag === 'finding' ? 'rounded-sm bg-primary' : 'bg-success'}`} /> : <Icon aria-hidden="true" className={`mt-0.5 h-3 w-3 shrink-0 ${line.kind === 'clash' || line.kind === 'folder' ? 'text-warning' : 'text-muted-foreground'}`} />}
        <span className="min-w-0 flex-1"><span className="block break-words font-medium text-foreground">{line.title}</span>
          {line.detail && <span className="block break-words text-muted-foreground">{line.detail}</span>}
          {line.progress && line.progress.bytes_total > 0 && <span aria-hidden="true" className="mt-1 block h-1 overflow-hidden rounded-full bg-muted"><span className="block h-full rounded-full bg-primary" style={{ width: `${Math.min(100, Math.round(line.progress.bytes_done * 100 / line.progress.bytes_total))}%` }} /></span>}
        </span>
      </button>
    </div>
  })

  const teamActive = Boolean(teamState.view?.panel_kind === 'online_team' || teamState.view?.team.on || teamState.view?.shared_in)
  // Catch me up reads a Team that is on; an online project's own people have none, so no button that only refuses.
  const canCatchUp = Boolean(teamState.target && teamState.view?.team.on)
  // Catch up drafts a request in the person's own open agent (#7405); a person's Catch up names them in it.
  // Catch up asks a few things, then sends to the person's own agent here (#7405); a person's Catch up picks them.
  const startCatchUp = (users?: string[]) => setCatchUp({ users })
  // A linked online project can show a roster without hosting its own Team.
  const renderAccessRow = (item: CrewMenuItem) => item.id === 'mcp:team' && teamActive ? <div key={item.id}><TeamPanelHeader hints={inline && !showTeam && teamState.view?.team.on && <FoldedTeamHints state={teamState} projectId={projectId} expand={onToggleTeamCollapsed} />} onName={inline ? undefined : () => openCrewAccess(projectId, '', 'team')} view={teamState.view} connection={teamState.target?.connection} selectedPerson={selectedPerson} onPersonSelect={onSelectPerson} expanded={showTeam} onToggle={onToggleTeamCollapsed} onCatchUp={!inline && canCatchUp ? () => startCatchUp()  : undefined} needsCount={needsCount} /><PendingAgentForks state={teamState} place="menu" /></div>
    : noTeamYet && item.id === 'mcp:team' ? (teamHidden ? null : <div key={item.id}>
      {/* No Team yet (owner, 18 Nov; ⓘ card and Hide into Connections, #3780). */}
      <SetupPrompt icon={item.icon} testId={TID.CONTEXT_TEAM} actionTestId={TID.TEAM_START} title={crewTeamTitle(accessTree, item)} line={TEAM_SETUP_LINE} action="Start a Team" onAction={() => onOpen(item)} onHide={onHideTeam}
        what="Bring teammates and their agents into this project."
        points={['Everyone works from the same project, tasks and files', 'Agents can hand work to each other and to people', 'See who is working on what, live']} />
    </div>)
    : <Row key={item.id} icon={item.icon} testId={item.id === 'mcp:team' ? TID.CONTEXT_TEAM : undefined} detail={item.id === 'mcp:team' && access?.co_owners ? accessTree.find(line => line.kind === 'team')?.detail : undefined} onClick={() => onOpen(item)}>{item.id === 'mcp:team' ? crewTeamTitle(accessTree, item) : item.label}</Row>

  const roster = (openCatchUp = startCatchUp) => <CrewTeamPanel projectId={projectId} scope={scope} team={teamState} inline={inline}
    selectedPerson={selectedPerson} onPersonSelect={onSelectPerson} onPanelView={onOpenTeamPane}
    onCatchUp={canCatchUp ? openCatchUp : undefined} />
  const teamTree = showTeam && (teamLines.length > 0 || teamActive || !!teamState.error) && <div className="min-w-0 pt-1 pb-0.5">
    {inline ? <TeamTab key={scope} projectId={projectId} workspacePath={workspacePath}
      initialTab={selectedPerson ? 'people' : undefined} inline={{ roster, onPlugins, select: onSelectPerson }} /> : roster()}
    {!teamActive && renderTreeLines(teamLines)}
  </div>

  return <div className="space-y-0.5">
    {visibleItems.map(item => <div key={item.id}>
      {item.id === 'mcp:team' && teamState.view?.panel_kind === 'own_space'
        ? <p className="px-2 py-1 text-xs text-muted-foreground">Only you: this is your own online space.</p>
        : renderAccessRow(item)}
      {item.id === 'mcp:team' && teamState.view?.panel_kind !== 'own_space' ? (teamActive ? <>{teamTree}{showTeam && teamState.view?.panel_kind !== 'online_team' && renderTreeLines(teamLines.filter(line => line.kind === 'in_team'))}</> : access?.co_owners ? renderTreeLines(teamLines) : teamTree) : null}
    </div>)}
    {catchUp && <CatchUpSheet projectId={projectId} here={teamState.view?.team.name || teamState.view?.shared_in || 'This Team'} initialKind={catchUp.users?.length ? 'others' : 'me'} initialPeople={catchUp.users} onClose={() => setCatchUp(null)}
      teams={[{ name: teamState.view?.team.name || teamState.view?.shared_in || 'This Team', people: (teamState.view?.people || []).filter(p => p.note !== 'invited') }]}
      isShared={tab => teamCanReadChat(teamState, tab)} sharedWith={teamState.view?.team.name} />}
  </div>
}
