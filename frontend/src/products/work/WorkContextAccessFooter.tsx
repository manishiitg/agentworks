import { hasTeamPanel } from './teamPanelKind'
import { Sparkle } from 'lucide-react'
import { useCatchUpActivity } from './useCatchUpActivity'
import { useTeamSetupsList } from './useTeamSetupsList'
import { FolderSync, Globe, LayoutDashboard, Link2, TriangleAlert, Users, type LucideIcon } from 'lucide-react'
import { PendingAgentForks } from '../../components/chat/PendingAgentForks'
import { SetupPrompt } from '../../components/workspace/SetupPrompt'
import { WorkspaceContextRow as Row } from '../../components/workspace/WorkspaceContextCard'
import { CrewTeamPanel } from './CrewTeamPanel'
import { openCrewAccess } from './MacSharedAgents'
import type { PeopleListSlot, TeamPanelSectionDisplay } from './TeamPanel'
import { TeamTab } from './TeamTab'
import { TeamPanelHeader } from './TeamPanelHeader'
import { OnlineAgentsSection } from './OnlineAgentsSection'
import { TeamPanelMenu, openTeamPanelSheet, teamPanelMenu, type TeamPanelSectionControl } from './TeamPanelShell'
import { availableTeamPanelSections, useTeamPanelPrefs } from './teamPanelPrefs'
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
  onOpen,
  onPlugins,
  onSelectPerson,
  onToggleTeamCollapsed,
  onHideTeam,
  brainPanelAvailable,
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
  onOpen: (item: CrewMenuItem) => void
  onPlugins?: () => void
  onSelectPerson: (id?: string) => void
  onToggleTeamCollapsed: () => void
  onHideTeam: () => void
  brainPanelAvailable?: boolean
}) {
  const panelPrefs = useTeamPanelPrefs(projectId, teamState.target)
  // Remote Control and Artifacts live in WorkContextToolsStrip (#5754); this footer owns Team rows.
  const visibleItems = accessItems.filter(item => item.id !== 'mcp:online' && item.id !== 'mcp:artifacts')
  const teamPanelActive = hasTeamPanel(teamState.view)
  if (visibleItems.length === 0 && !teamPanelActive) return null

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

  const roster = (onCatchUp: ((users?: string[]) => void) | null, list?: PeopleListSlot, sectionDisplay?: TeamPanelSectionDisplay) => <CrewTeamPanel projectId={projectId}
    scope={scope} team={teamState} selectedPerson={selectedPerson} onPersonSelect={onSelectPerson}
    onCatchUp={onCatchUp} list={list} sectionDisplay={sectionDisplay} />

  const renderAccessRow = (item: CrewMenuItem) => noTeamYet && item.id === 'mcp:team' ? (teamHidden ? null : <div key={item.id}>
      {/* No Team yet (owner, 18 Nov; ⓘ card and Hide into Connections, #3780). */}
      <SetupPrompt icon={item.icon} testId={TID.CONTEXT_TEAM} actionTestId={TID.TEAM_START} title={crewTeamTitle(accessTree, item)} line={TEAM_SETUP_LINE} action={teamState.unbound ? 'Start or join a Team' : 'Start a Team'} onAction={() => onOpen(item)} onHide={onHideTeam}
        what="Bring teammates and their agents into this project."
        points={['Everyone works from the same project, tasks and files', 'Agents can hand work to each other and to people', 'See who is working on what, live']} />
    </div>)
    : <Row key={item.id} icon={item.icon} testId={item.id === 'mcp:team' ? TID.CONTEXT_TEAM : undefined} detail={item.id === 'mcp:team' && access?.co_owners ? accessTree.find(line => line.kind === 'team')?.detail : undefined} onClick={() => onOpen(item)}>{item.id === 'mcp:team' ? crewTeamTitle(accessTree, item) : item.label}</Row>

  const renderTeamPanel = () => {
    const effectiveBrainPanelAvailable = brainPanelAvailable ?? (access?.role !== 'user')
    const menu = teamState.view ? teamPanelMenu(teamState.view) : []
    const sections = teamState.view ? availableTeamPanelSections(teamState.view, menu.map(item => item.key), { includeBrain: !effectiveBrainPanelAvailable }) : []
    const sectionControl: TeamPanelSectionControl | undefined = sections.length > 0 ? {
      sections,
      hidden: panelPrefs.hidden,
      onToggle: key => panelPrefs.toggleSection(key),
      onOpenHidden: key => {
        if (!showTeam) onToggleTeamCollapsed()
        openTeamPanelSheet(projectId, key)
      },
    } : undefined
    return <>
      <TeamPanelHeader view={teamState.view} connection={teamState.target?.connection}
        menu={teamState.view && <TeamPanelMenu menu={menu} sectionControl={sectionControl} onPick={key => { if (!showTeam) onToggleTeamCollapsed(); openTeamPanelSheet(projectId, key) }} />}
        hints={!showTeam && <FoldedTeamHints state={teamState} projectId={projectId} expand={onToggleTeamCollapsed} />}
        onAddPeople={() => openTeamPanelSheet(projectId, 'people')}
        selectedPerson={selectedPerson} onPersonSelect={id => {
          // Opening the sheet clears the person, so choose them after it.
          if (id && showTeam) openTeamPanelSheet(projectId, 'people')
          onSelectPerson(id)
        }} expanded={showTeam}
        onToggle={onToggleTeamCollapsed} needsCount={needsCount} />
      <PendingAgentForks state={teamState} place="menu" />
      {showTeam && <div className="min-w-0 pt-1 pb-0.5">
        <TeamTab key={scope} projectId={projectId} workspacePath={workspacePath} brainPanelAvailable={effectiveBrainPanelAvailable}
          initialTab={selectedPerson ? 'people' : undefined} inline={{ roster, onPlugins, select: onSelectPerson }} />
      </div>}
    </>
  }

  if (visibleItems.length === 0) {
    return <div className="space-y-0.5"><div>{renderTeamPanel()}</div></div>
  }

  return <div className="space-y-0.5">
    {visibleItems.map(item => {
      if (item.id !== 'mcp:team') return <div key={item.id}>{renderAccessRow(item)}</div>
      if (teamState.view?.panel_kind === 'own_space') {
        return <div key={item.id} className="space-y-1">
          <p className="px-2 py-1 text-xs text-muted-foreground">Only you: this is your own online space.</p>
          <OnlineAgentsSection />
        </div>
      }
      if (!teamPanelActive) {
        return <div key={item.id}>{renderAccessRow(item)}{renderTreeLines(teamLines)}<OnlineAgentsSection /></div>
      }
      return <div key={item.id}>{renderTeamPanel()}</div>
    })}
  </div>
}
