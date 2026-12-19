import { TeamPanelRow } from './TeamPanelRow'
import { ProjectTeamSelectionDialog } from './ProjectTeamSelectionDialog'
import { hasTeamPanel } from './teamPanelKind'
import { TeamContext } from './TeamContext'
import * as DropdownMenu from '@radix-ui/react-dropdown-menu'
import { TeamInstructions } from './TeamInstructions'
import { captureChatIdentity } from '../../utils/chatIdentity'
import { PagePinMenu } from './PagePinMenu'
import { PROJECT_PAGE_BODY, ProjectBackButton, ProjectPageHeader } from '../../components/workspace/ProjectPageHeader'
import { Avatar, type AvatarFields } from '../../components/ui/Avatar'
import { useEffect, useRef, useState, type ReactNode } from 'react'
import { BookOpen, ChevronRight, Folder, Loader2, Terminal, X } from 'lucide-react'
import { useLiveRefetch } from '../../hooks/useLiveRefetch'
import api, { getAuthToken, getDesktopApiBaseUrl } from '../../services/api'
import { desktopMachineRequest } from '../../services/desktopConnections'
import { useChatStore } from '../../stores/useChatStore'
import { Button } from '../../components/ui/Button'
import { sendToOpenChat } from '../../utils/agentPurposeDraft'
import { openTeamSetupChat } from './teamSetupChat'
import { openAppPage } from '../../utils/appNavigation'
import ModalPortal from '../../components/ui/ModalPortal'
import { answerTeamInvite, changeCrewPerson, onlineTeamTarget, crewPeople, saveTeam, switchTeam, teamChanged, teamError, teamFailure, teamFolders, teamRequest, useTeamTab, type CrewPeopleAction, type CrewPeopleChange, type CrewPeoplePerson, type CrewPeopleTeam, type CrewPeopleView, type TeamConfirm, type Team, type TeamFolderListing, type TeamInvite, type TeamJoinPreview, type TeamTabAgent, type TeamTabPerson, type TeamTabView, type TeamTarget } from './teamApi'
import { TeamSyncPanel } from './TeamSyncPanel'
import { openCrewFilesFolder, pendingCrewTeamSection, type CrewTeamSection } from './MacSharedAgents'
import { CrewWhereRow } from './CrewWorksElsewhere'
import { TeamWizard } from './TeamWizard'
import { TeamKit } from './TeamKit'
import { TeamAlwaysOnAgents } from './TeamAlwaysOnAgents'
import { useCatchUpActivity } from './useCatchUpActivity'
import { CrewTeamPanel } from './CrewTeamPanel'
import type { PeopleListSlot, TeamPanelSectionDisplay } from './TeamPanel'
import { TeamHubLiveBoard } from './TeamHubLiveBoard'
import { useTeamSetupsList } from './useTeamSetupsList'
import ProfileSettings from '../../components/workspace/ProfileSettings'
import { InviteShareList } from './InviteShareList'
import { TeamPanelHeader, teamPanelMenu, type TeamPanelSectionControl, type TeamPanelSheetKey } from './TeamPanelShell'
import { InlineTeamCatchUp } from './InlineTeamCatchUp'
import { applyInviteShares, shareableAgents, useInviteShareTicks } from './inviteShares'
import { TeamOnboardingRow } from './TeamOnboardingRow'
import { OnlineAgentsSection } from './OnlineAgentsSection'
import { availableTeamPanelSections, useTeamPanelPrefs, type TeamPanelSectionKey } from './teamPanelPrefs'

type Person = AvatarFields & { id: string; username: string; email?: string }

const mb = (bytes: number) => `${(bytes / (1 << 20)).toFixed(bytes < 10 << 20 ? 1 : 0)} MB`
const sizeLine = (size?: { files: number; bytes: number }) => size ? `${size.files.toLocaleString()} ${size.files === 1 ? 'file' : 'files'} · ${mb(size.bytes)}` : ''
export const teamCard = 'team-section-card space-y-2.5 rounded-xl border border-border px-4 py-3 text-sm'
const card = teamCard
const shortName = (name: string) => name.split('@')[0] || name
// The folder the server shares when a Team turns on with none chosen (crewTeamDefaultFolder).
const DEFAULT_TEAM_FOLDER = 'team'

/** The one saving pattern of these cards (owner, 6 Nov): only the clicked control shows it is working. */
export function Saving({ on, children }: { on: boolean; children: ReactNode }) {
  return on ? <Loader2 aria-label="Saving" className="h-3.5 w-3.5 shrink-0 animate-spin text-muted-foreground" /> : <>{children}</>
}

/** Which control of a card is saving (its key), and one call that runs a save under it and keeps its error. */
function useSave() {
  const [pending, setPending] = useState('')
  const [error, setError] = useState('')
  const run = async (key: string, save: () => Promise<unknown>) => {
    setPending(key); setError('')
    try { await save(); return true } catch (e) { setError(teamFailure(e).message); return false } finally { setPending('') }
  }
  return { pending, error, setError, run }
}

const askTitle = 'Ask your AI agent how to set this up'
// Before Mac online pairs the Mac app's own Crew there is no server reply with the cards' messages yet.
const UNPAIRED_ASKS: Record<string, string> = {
  team: 'Help me set up a Team for this project: explain how Team sharing works in plain words, check whether this project is online yet, and guide me through adding teammates and choosing what to share.',
  mac: 'Explain Remote Control for this project: is it on, and what turning it on lets me do from the website, my phone and my other apps. Help me turn it on.',
  publish: 'Help me publish this project to the server.',
}

/** The small Ask pill on every Access/Team card (owner, 6 Nov): sends the server's message for the card (or the
 * prompt given) to the viewer's own agent, which looks first and changes only when the person says so.
 * Team setup (card="team") opens a fresh dedicated setup chat so it never inherits an imported work chat (#7309). */
export function AskButton({ projectId, card, prompt, label = 'Ask' }: { projectId: string; card?: string; prompt?: string; label?: string }) {
  const { view } = useTeamTab(projectId)
  const [opening, setOpening] = useState(false)
  const text = prompt || (card ? view?.asks?.[card] || UNPAIRED_ASKS[card] : '') || ''
  const isTeamSetup = card === 'team'
  const handleClick = () => {
    if (isTeamSetup) {
      if (opening) return
      setOpening(true)
      void openTeamSetupChat(projectId, text, 'team_setup_ask')
        .then(result => {
          if (!result) useChatStore.getState().addToast('Could not open a fresh Team setup chat. Try again.', 'error')
        })
        .finally(() => setOpening(false))
      return
    }
    if (!sendToOpenChat(projectId, text)) useChatStore.getState().addToast('Open one of your own agent chats in this project, then try again.', 'info')
  }
  return <button type="button" title={askTitle} aria-label={label === 'Ask' ? askTitle : label} disabled={!text || opening} className="shrink-0 rounded-full border border-border px-2.5 py-0.5 text-xs hover:bg-muted disabled:opacity-50"
    onClick={handleClick}>{label}</button>
}

/** One read of the Crew's folders through the server (a size: path=…); undefined until it answers. */
function useFolderSize(target: TeamTarget, query?: string) {
  const [size, setSize] = useState<TeamFolderListing>()
  useEffect(() => {
    setSize(undefined)
    if (query === undefined) return
    let active = true
    void teamFolders(target, query).then(data => { if (active) setSize(data) }).catch(() => {})
    return () => { active = false }
  }, [target.project, target.connection, query]) // eslint-disable-line react-hooks/exhaustive-deps
  return size
}

/**
 * The Team tab (owner, 5 Nov, approved mockup "Single Team Tab"): the same tab for the owner and every teammate, in
 * the Mac app and on the website, for a Mac Crew and a Crew on the server. The server's /tab reply writes every row
 * and says what this person may change, and its /folders reads the Crew's folders where the Crew is; this only shows
 * them and sends the person's choices.
 */
/** The Team page. agents is the Agents tab's content (ShareCrew's own agents and actions, owner 12 Nov). */
/** How a Mac project not yet online goes online for its Team (#3797): the servers this Mac is signed in to, the call
 * that turns Mac online on through one of them, and the way to sign in to a first one. */
export type TeamGoOnline = {
  servers: { id: string; name: string }[]
  go: (server: string) => Promise<boolean>
  signIn: () => void
  machineName?: string
  sshConnectionId?: string
  onJoined?: () => void
}

// A Mac project that just went online for its Team, kept across the Team page's remount (the unpaired page and the
// paired one are different trees): its first Team read may still fail while the connection settles, so the page keeps
// saying it is going online for a short while instead of flashing an error, and the wizard counts the Where step.
const wentOnline = new Map<string, { at: number; server: string }>()
const SETTLE_MS = 30000

/** The server a Mac project is still going online on for its Team, or "" once settled. */
export function teamSettlingServer(projectId: string): string {
  const entry = wentOnline.get(projectId)
  return entry && Date.now() - entry.at < SETTLE_MS ? entry.server : ''
}

type TeamDestination = CrewTeamSection | 'settings' | 'context' | 'catch_up' | 'panel_agents' | 'panel_people'
// Places inside the people list itself (Working now, Search agents). In the Team panel they are sheets: the panel shows
// no people list (owner, 19 Dec).
const insidePeople: TeamDestination[] = ['people', 'live', 'agents']
const panelSheetFor: Partial<Record<TeamDestination, TeamDestination>> = { people: 'panel_people', live: 'panel_people', agents: 'panel_agents' }

function mapSheetKey(key: TeamPanelSheetKey | TeamDestination): TeamDestination {
  if (key === 'brain') return 'context'
  if (key === 'agents') return 'panel_agents'
  if (key === 'people') return 'panel_people'
  return key as TeamDestination
}

function sheetSectionKey(tab: TeamDestination | undefined, includeBrain: boolean): TeamPanelSectionKey | undefined {
  if (tab === 'catch_up') return 'catch_up'
  if (tab === 'onboarding') return 'onboarding'
  if (tab === 'context') return includeBrain ? 'brain' : undefined
  if (tab === 'panel_agents') return 'agents'
  return undefined
}

export function TeamTab({ projectId, workspacePath, goOnline, onBack, agents, people, initialTab, inline, brainPanelAvailable = true }: { inline?: { onPlugins?: () => void; roster: (catchUp: ((users?: string[]) => void) | null, list?: PeopleListSlot, sectionDisplay?: TeamPanelSectionDisplay) => ReactNode; select: (id?: string) => void }; projectId: string; goOnline?: TeamGoOnline; onBack?: () => void; agents?: ReactNode; people?: ReactNode; workspacePath?: string; initialTab?: CrewTeamSection; brainPanelAvailable?: boolean }) {
  const state = useTeamTab(projectId)
  const [section, setSection] = useState<{ project: string; tab: TeamDestination } | undefined>(() => {
    const requested = initialTab ?? (inline ? undefined : pendingCrewTeamSection(projectId))
    return requested ? { project: projectId, tab: requested } : undefined
  })
  useEffect(() => {
    const requested = inline ? undefined : pendingCrewTeamSection(projectId)
    if (requested) setSection({ project: projectId, tab: requested })
    const open = (event: Event) => {
      const detail = (event as CustomEvent<{ projectId: string; teamSection?: CrewTeamSection }>).detail
      if (inline && detail?.teamSection !== 'onboarding' && detail?.teamSection !== 'online') return
      if (detail?.projectId === projectId) setSection(detail.teamSection ? { project: projectId, tab: detail.teamSection } : undefined)
    }
    // The sidebar's ⚙ menu lives on the footer's Team row, outside this panel.
    const sheet = (event: Event) => {
      const detail = (event as CustomEvent<{ projectId: string; key: TeamPanelSheetKey }>).detail
      if (detail?.projectId === projectId) { inline?.select(undefined); setSection({ project: projectId, tab: mapSheetKey(detail.key) }) }
    }
    window.addEventListener('agentworks:open-crew-access', open)
    window.addEventListener('agentworks:team-panel-sheet', sheet)
    return () => { window.removeEventListener('agentworks:open-crew-access', open); window.removeEventListener('agentworks:team-panel-sheet', sheet) }
  }, [projectId, !!inline])
  const { view, target, error } = state
  // While going online, a failed first read is tried again instead of shown.
  const retryTeam = state.retry
  useEffect(() => {
    if (!error || !teamSettlingServer(projectId)) return
    const timer = setTimeout(retryTeam, 2000)
    return () => clearTimeout(timer)
  }, [error, projectId, retryTeam])
  const activity = useCatchUpActivity(view, target)
  const panelPrefs = useTeamPanelPrefs(projectId, target)
  const macTeam = view?.panel_kind === 'mac_team'
  const setups=useTeamSetupsList(target,projectId,hasTeamPanel(view)&&!!view?.team_panel?.setups&&!error)
  const requested = section?.project === projectId ? section.tab : undefined
  useEffect(() => {
    if (view && hasTeamPanel(view) && !view.team_panel) console.info('[CREW_TEAM] event=team_panel_missing', { project: projectId, kind: view.panel_kind })
  }, [projectId, view?.panel_kind, !!view?.team_panel])
  const [notice, setNotice] = useState('') // the server's line after a partly saved wizard, until dismissed
  const [personId, setPersonId] = useState<string>()
  const [liveRefusalNote, setLiveRefusalNote] = useState('')
  useEffect(() => { setPersonId(undefined); setLiveRefusalNote('') }, [projectId, section?.tab])
  useEffect(() => {
    const show = (event: Event) => setNotice(String((event as CustomEvent).detail || ''))
    window.addEventListener('agentworks:team-notice', show)
    return () => window.removeEventListener('agentworks:team-notice', show)
  }, [])
  const [noTeam, setNoTeam] = useState(false) // Cancel on the first step: nothing is saved, the normal tab shows until it is reopened
  const [starting, setStarting] = useState(false) // the Team switch was flipped on a Mac project not yet online
  // The way back to the workspace: beside the tabs, or above the People card before Mac online (owner, 18 Nov).
  const back = onBack && <ProjectBackButton onClick={onBack}/>
  // The one People list (#7981) is read wherever this Team has people: the roster shows its rows, roles and menus.
  const peopleList = usePeopleList(target, view || undefined, Boolean(view && target && (view.team.on || view.panel_kind === 'online_team'))).slot
  // Where the server has company Teams on there is no Start Team (#8127 Phase 4): the button puts the project online,
  // then + Add a person or Team shares it.
  const shareByAdding = useCompanyTeamsOn(state.unbound ? goOnline?.servers : undefined)
  // The Mac app's own Crew before Mac online pairs it: the Team is off, and turning it on turns Mac online on too.
  if (state.unbound) return <div>
    {back && <ProjectPageHeader title="Team" onBack={onBack}/>}
    <div className={PROJECT_PAGE_BODY}>
      {goOnline && starting
        ? <WhereStep projectId={projectId} online={goOnline} onCancel={() => setStarting(false)} />
        : <>
          <section aria-label="People" className={card}>
            <div className="flex items-center gap-2">
              <h3 className="flex-1 font-semibold">People</h3>
            </div>
            <p className="text-xs text-muted-foreground">{shareByAdding ? 'Only you work here. Add a person or Team to share this project.' : 'Start a Team for this project or join one you have access to.'}</p>
            {goOnline && <Button size="sm" variant="outline" onClick={() => { if (goOnline.servers.length) setStarting(true); else goOnline.signIn() }}>{shareByAdding ? 'Add a person or Team' : 'Start Team'}</Button>}
            <NeverOnlinePeople projectId={projectId} sshConnection={goOnline?.sshConnectionId} />
          </section>
          {goOnline && goOnline.servers.length > 0 && (
            <JoinTeamCard
              key={JSON.stringify([projectId, goOnline.sshConnectionId, goOnline.servers.map(server => server.id)])}
              projectId={projectId}
              sshConnectionId={goOnline.sshConnectionId}
              machineName={goOnline.machineName || 'this machine'}
              servers={goOnline.servers}
              onJoined={goOnline.onJoined}
            />
          )}
        </>}
    </div>
  </div>
  const settling = wentOnline.get(projectId)
  const settlingServer = teamSettlingServer(projectId)
  if (settlingServer && (!view || !target)) return <p role="status" className="flex items-center gap-2 p-4 text-sm text-muted-foreground"><Loader2 aria-hidden="true" className="h-4 w-4 animate-spin" />Putting this project online on {settlingServer}…</p>
  // A failed Team read says what still works and offers one retry (approved mockup, #8102).
  if (!view || !target) return error ? <div role="alert" className="space-y-2 p-4 text-xs text-muted-foreground"><p>{error} Your own chats still work.</p>
    <Button size="sm" variant="outline" onClick={retryTeam}>Try again</Button></div> : <p role="status" className="p-4 text-sm text-muted-foreground">Loading Team…</p>
  const { team } = view
  const online = !team.on && !!people
  // The Team panel (owner approved mockup and "new mock is final", 14 Dec, #8102): no tabs; the people list is the page,
  // and everything else is a sheet from the ⚙ menu with ‹ Back.
  const shell = !online && hasTeamPanel(view) ? view.team_panel ?? {} : undefined
  const sheet = shell && requested ? panelSheetFor[requested] ?? requested : undefined
  const selected: TeamDestination = sheet ?? (requested && insidePeople.includes(requested) ? requested : 'people')
  const current = shell && !sheet ? 'home' : sheet ? '' : 'people'
  const working = (view.reachable || []).filter(r => r.activity === 'running' || r.activity === 'waiting').length
  const choose = (tab: TeamDestination) => {
    if (inline) {
      if ((current === 'people' || current === 'home') && tab !== 'people') inline.select(undefined)
      console.info('[CREW_TEAM] event=sidebar_tab', { project: projectId, tab })
    }
    setPersonId(undefined)
    setSection({ project: projectId, tab })
  }
  if (team.on) wentOnline.delete(projectId)
  if (view.new_team && !noTeam && !online) return <TeamWizard target={target} onNo={() => setNoTeam(true)} offset={settling ? 1 : 0} />
  const catchUp = null
  const panelMenu = teamPanelMenu(view)
  const includeBrain = !brainPanelAvailable
  const panelSections = shell ? availableTeamPanelSections(view, panelMenu.map(item => item.key), { includeBrain }) : []
  const hasOnboardingSection = panelSections.some(item => item.key === 'onboarding')
  const hideWithToast = (key: TeamPanelSectionKey, label: string) => {
    panelPrefs.hideSection(key)
    useChatStore.getState().addToast(`Moved ${label} to ⚙`, 'info')
  }
  const sectionControl: TeamPanelSectionControl | undefined = panelSections.length > 0 ? {
    sections: panelSections,
    hidden: panelPrefs.hidden,
    onToggle: key => {
      const wasHidden = panelPrefs.hidden.has(key)
      panelPrefs.toggleSection(key)
      if (!wasHidden && sheetSectionKey(sheet, includeBrain) === key) setSection(undefined)
    },
    onOpenHidden: key => choose(mapSheetKey(key)),
  } : undefined
  const activeSheetSection = sheetSectionKey(sheet, includeBrain)
  const canPinSheet = Boolean(activeSheetSection && panelPrefs.hidden.has(activeSheetSection))
  const showCatchUp = !panelPrefs.hidden.has('catch_up')
  const showOnboarding = hasOnboardingSection && !panelPrefs.hidden.has('onboarding')
  const showBrain = includeBrain && !panelPrefs.hidden.has('brain')
  const showAgents = !panelPrefs.hidden.has('agents')
  const allPanelSectionsHidden = panelSections.length > 0 && panelSections.every(item => panelPrefs.hidden.has(item.key))
  const homeSectionDisplay: TeamPanelSectionDisplay = {
    showAgents,
    showPeople: false,
    onHideAgents: () => hideWithToast('agents', 'Team Agents'),
  }
  return <div data-team-sidebar={inline ? "true" : undefined} className="mx-auto w-full min-w-0 max-w-md text-sm">
    {/* One title (owner, 19:38): in the sidebar the footer's Team row is the header and holds the ⚙ menu. */}
    {shell && !inline && <div className="sticky top-0 z-10 border-b border-border bg-background px-3 py-2">
      <TeamPanelHeader name={team.name} header={view.team_panel?.header} online={view.team_panel?.online} menu={panelMenu} sectionControl={sectionControl} back={back} pin={<PagePinMenu projectId={projectId} page="team"/>} onPick={key => choose(key as TeamDestination)} />
    </div>}
    {online && <div className={inline ? 'pb-1' : 'sticky top-0 z-10 space-y-2 border-b border-border bg-background px-3 py-2'}>
      {!inline && <div className="flex items-center gap-2">
        {back}
        <h2 className="min-w-0 flex-1 truncate font-semibold">{view.team_panel?.header || 'Team' + (team.name ? ' · ' + team.name : '')}</h2>
        <PagePinMenu projectId={projectId} page="team"/>
      </div>}
    </div>}
    <div className={inline ? "min-w-0 space-y-3 pt-2" : "min-w-0 space-y-3 p-3"}>
      {notice && <p role="alert" className="flex items-start gap-2 rounded-lg border border-destructive/40 px-3 py-2 text-xs text-destructive"><span className="min-w-0 flex-1">{notice}</span><button type="button" aria-label="Dismiss" onClick={() => setNotice('')} className="shrink-0 hover:text-foreground"><X className="h-3.5 w-3.5" /></button></p>}
      <div className="min-w-0 space-y-3">
        {sheet && <div className="flex items-center justify-between gap-2">
          <button type="button" className="text-xs font-medium text-primary hover:underline" onClick={() => { inline?.select(undefined); setSection(undefined) }}>‹ Back</button>
          {canPinSheet && activeSheetSection && <button type="button" onClick={() => { panelPrefs.showSection(activeSheetSection); setSection(undefined) }}
            className="rounded-md border border-border bg-background px-2 py-0.5 text-[11px] font-medium hover:bg-muted">Pin to panel</button>}
        </div>}
        {shell && current === 'home' && <>
          {allPanelSectionsHidden ? (
            <div className="space-y-2 rounded-xl border border-dashed border-border px-3 py-4 text-center text-xs text-muted-foreground">
              <p>All Team sections are tucked into ⚙.</p>
              <button type="button" onClick={panelPrefs.showAll}
                className="rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:bg-primary/90">Show all</button>
            </div>
          ) : <>
            {(team.on || view.panel_kind === 'online_team') && <>
              {showCatchUp && <InlineTeamCatchUp key={activity.key ?? projectId} projectId={projectId} view={view} target={target} activity={activity} onHide={() => hideWithToast('catch_up', 'Catch up')} />}
              {showOnboarding && <TeamOnboardingRow key={JSON.stringify([captureChatIdentity(), target.connection, target.sshConnection, target.project, projectId, workspacePath])}
                list={setups.data} project={target.project} workspacePath={view.team_panel?.setups ? workspacePath : undefined} onOpen={() => choose('onboarding')} onHide={() => hideWithToast('onboarding', 'Onboarding')} />}
              {showBrain && <TeamPanelRow icon={BookOpen} label="Team Brain" onClick={() => choose('context')}
                action={<button type="button" aria-label="Hide Team Brain" title="Hide Team Brain into ⚙" onClick={() => hideWithToast('brain', 'Team Brain')}
                  className="shrink-0 rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground">Hide</button>} />}
            </>}
            {!team.on && view.panel_kind !== 'online_team' ? <PeopleCard view={view} target={target} projectId={projectId} onPerson={setPersonId} />
              : inline ? inline.roster(catchUp, peopleList, homeSectionDisplay)
              : <CrewTeamPanel scope={projectId} projectId={projectId} team={state} selectedPerson={personId} onPersonSelect={setPersonId} onCatchUp={catchUp} list={peopleList} sectionDisplay={homeSectionDisplay} />}
          </>}
          <OnlineAgentsSection teamProjects={(view.online_projects || []).map(project => project.project_id)} />
        </>}
        {selected === 'catch_up' && <InlineTeamCatchUp key={activity.key ?? projectId} projectId={projectId} view={view} target={target} activity={activity} />}
        {selected === 'panel_agents' && (inline
          ? inline.roster(catchUp, peopleList, { sheet: true, showAgents: true, showPeople: false, agentsExpanded: true })
          : <CrewTeamPanel scope={projectId} projectId={projectId} team={state} selectedPerson={personId} onPersonSelect={setPersonId} onCatchUp={catchUp} list={peopleList} sectionDisplay={{ sheet: true, showAgents: true, showPeople: false, agentsExpanded: true }} />)}
        {selected === 'panel_people' && (inline
          ? inline.roster(catchUp, peopleList, { sheet: true, showAgents: false, showPeople: true, peopleExpanded: true })
          : <CrewTeamPanel scope={projectId} projectId={projectId} team={state} selectedPerson={personId} onPersonSelect={setPersonId} onCatchUp={catchUp} list={peopleList} sectionDisplay={{ sheet: true, showAgents: false, showPeople: true, peopleExpanded: true }} />)}
        {current === 'people' && inline?.roster(catchUp, peopleList)}
        {current === 'people' && !inline && <>
          {/* One list (#7981): the roster with each person's role and menu, then the Teams and Add a person. */}
          {!online && (team.on || view.panel_kind === 'online_team') ? <CrewTeamPanel scope={projectId} projectId={projectId} team={state} selectedPerson={personId}
              onPersonSelect={setPersonId} onCatchUp={catchUp} list={peopleList} />
            : <PeopleCard view={view} target={target} projectId={projectId} onPerson={setPersonId} />}
          {/* The Live board ("Working now"); where company Teams are on the People list is the one place for members and
              the panel opens straight on it (#8127). */}
          {online && macTeam && !view.team_panel?.company_teams && <details key={'activity-' + selected} open={selected === 'live'} className={card}>
            <summary className="cursor-pointer font-medium">Working now · {working}</summary>
          <div className="space-y-3">
            {liveRefusalNote && (
              <div role="status" className="flex items-start justify-between gap-2 rounded-xl border border-amber-500/35 bg-amber-500/10 px-3 py-2 text-xs text-foreground">
                <span>{liveRefusalNote}</span>
                <button type="button" aria-label="Dismiss notice" onClick={() => setLiveRefusalNote('')} className="shrink-0 text-muted-foreground hover:text-foreground">
                  <X className="h-3.5 w-3.5" />
                </button>
              </div>
            )}
            <TeamHubLiveBoard
              target={target}
              projectId={projectId}
              teamState={state}
              view={view}
              onSelectTab={tab => setSection({ project: projectId, tab })}
              onRefusalNote={setLiveRefusalNote}
            />
          </div>
          </details>}
          {online && <details key={'search-' + selected} open={selected === 'agents' || online && requested === 'agents'} className={card}>
            <summary className="cursor-pointer font-medium">Search agents</summary>
            <section aria-label="Agents" className="pt-2">{agents}</section>
          </details>}
        </>}
        {selected === 'context' && <TeamContext key={[captureChatIdentity(), target.connection, target.sshConnection, target.project].join(':')} target={target} projectId={projectId} />}
        {(selected === 'instructions' || selected === 'sync') && <TeamInstructions target={target} projectId={projectId} refreshKey={setups.version} />}
        {selected === 'onboarding' && (setups.error?<p role="alert" className="text-sm text-destructive">{setups.error}</p>:<TeamKit sharedPlugins={macTeam} onPlugins={inline?.onPlugins} workspacePath={workspacePath} key={`${captureChatIdentity()}:${target.connection||''}:${target.project}`} target={target} projectId={projectId} list={setups.data} refreshKey={setups.version} folder={team.folder.folders?.find(item=>!item.file)?.path}/>)}
        {selected === 'online' && liveRefusalNote && <p role="status" className="rounded-xl border border-amber-500/35 bg-amber-500/10 px-3 py-2 text-xs text-foreground">{liveRefusalNote}</p>}
        {selected === 'online' && <TeamAlwaysOnAgents target={target} projectId={projectId} view={view} onSelectTab={tab => setSection({ project: projectId, tab })} onRefusalNote={setLiveRefusalNote} />}
        {selected === 'settings' && <>
          <h3 className="font-semibold">Team settings</h3>
          {inline ? <PeopleCard view={view} target={target} projectId={projectId} onPerson={id => { choose('people'); inline.select(id) }} />
            : <button type="button" className="text-primary hover:underline" onClick={() => choose('people')}>Manage people and invitations</button>}
          {view.can_leave && view.leave_confirm && <LeaveTeam target={target} confirm={view.leave_confirm} />}
          {view.stop_confirm && <details className="border-t border-border pt-2 text-xs">
            <summary className="mb-2 cursor-pointer font-medium">Manage Team</summary>
            <StopTeam view={view} target={target} confirm={view.stop_confirm} />
          </details>}
        </>}
        {selected === 'sync' && (() => {
          const sharedFolder = team.folder.folders?.find(item => !item.file)?.path
          return <><FolderLine view={view} target={target} projectId={projectId} />{team.on && <CrewWhereRow projectId={projectId} />}{team.folder_access ? <section aria-label="Files" className={card}><div className="flex flex-wrap items-center gap-2"><h3 className="flex-1 font-semibold">Files</h3>{sharedFolder && <button type="button" onClick={() => openCrewFilesFolder(projectId, sharedFolder)} className="team-open-files inline-flex shrink-0 items-center gap-1 rounded-full border border-border px-2.5 py-0.5 text-xs hover:bg-muted"><Folder className="h-3 w-3 text-amber-500" aria-hidden="true" />Open files</button>}<AskButton projectId={projectId} card="sync" /></div><TeamSyncPanel target={target} name={team.name} projectId={projectId} server={view.sync} /></section> : <p className="text-xs text-muted-foreground">Nothing to sync yet.</p>}</>
        })()}
      </div>
    </div>
  </div>
}

function Dot({ on }: { on: boolean }) {
  return <span aria-hidden="true" className={`mr-1.5 inline-block h-1.5 w-1.5 rounded-full align-middle ${on ? 'bg-emerald-500' : 'bg-muted-foreground/40'}`} />
}

/** A Crew on the Mac that was never online has no server record, so only the Mac app's own server can say why its
 * people list is closed: one greyed line, the server's. */
/** Where does the Team work (#3797, approved mockup): a Mac project not yet online picks the server its Team meets on
 * and goes online right here; with one server it goes at once. Continuing waits for the Team page to load. */
function WhereStep({ projectId, online, onCancel }: { projectId: string; online: TeamGoOnline; onCancel: () => void }) {
  const only = online.servers.length === 1 ? online.servers[0].id : ''
  const [server, setServer] = useState(only)
  const [going, setGoing] = useState(false)
  const [failed, setFailed] = useState(false)
  const name = online.servers.find(item => item.id === server)?.name || 'the server'
  const go = async (id: string) => {
    setGoing(true); setFailed(false)
    wentOnline.set(projectId, { at: Date.now(), server: online.servers.find(item => item.id === id)?.name || 'the server' })
    const ok = await online.go(id)
    if (!ok) { wentOnline.delete(projectId); setFailed(true); setGoing(false) }
  }
  const started = useRef(false)
  useEffect(() => { if (only && !started.current) { started.current = true; void go(only) } }, [only]) // eslint-disable-line react-hooks/exhaustive-deps
  return <section aria-label="Where does the Team work" className="rounded-xl border border-border text-sm">
    <div className="space-y-2 px-4 py-4">
      <h3 className="text-[15px] font-semibold">Where does the Team work?</h3>
      <p className="pb-1 text-xs text-muted-foreground">Your Team meets on a server. This project goes online there so teammates can reach it. Your files and chats stay on {online.machineName || 'this Mac'}.</p>
      {!only && <div role="radiogroup" aria-label="Server" className="space-y-2">{online.servers.map(item => <button key={item.id} type="button" role="radio" aria-checked={server === item.id} disabled={going}
        onClick={() => setServer(item.id)} className={`flex w-full items-center gap-2.5 rounded-lg border px-3 py-2.5 text-left ${server === item.id ? 'border-primary bg-primary/5' : 'border-border'} disabled:opacity-60`}>
        <span aria-hidden="true" className={`h-4 w-4 shrink-0 rounded-full border-[1.5px] ${server === item.id ? 'border-primary bg-primary' : 'border-muted-foreground'}`} />
        <span className="truncate font-medium">{item.name}</span>
      </button>)}</div>}
      {going && <p role="status" className="flex items-center gap-2 text-xs text-muted-foreground"><Loader2 aria-hidden="true" className="h-3.5 w-3.5 animate-spin" />Putting this project online on {name}…</p>}
      {failed && <p role="alert" className="text-xs text-destructive">Couldn't put this project online on {name}. Nothing was changed; check your connection and try again.</p>}
    </div>
    <div className="flex justify-end gap-2 border-t border-border px-4 py-3">
      <Button size="sm" variant="outline" disabled={going} onClick={onCancel}>Cancel</Button>
      <Button size="sm" disabled={going || !server} onClick={() => void go(server)}>{failed ? 'Try again' : 'Put this project online'}</Button>
    </div>
  </section>
}

/** Whether a server this Mac is signed in to has company Teams on (its own /api/company-teams answer), for the copy of a
 * Mac project that is not online yet. */
function useCompanyTeamsOn(servers?: { id: string }[]) {
  const [on, setOn] = useState(false)
  const ids = (servers || []).map(item => item.id).join(',')
  useEffect(() => {
    let active = true
    setOn(false)
    for (const id of ids ? ids.split(',') : []) {
      void api.get<{ on?: boolean }>('/api/company-teams', { connection: id, skipSessionContext: true }).then(r => { if (active && r?.data?.on) setOn(true) }).catch(() => undefined)
    }
    return () => { active = false }
  }, [ids])
  return on
}

function NeverOnlinePeople({ projectId, sshConnection }: { projectId: string; sshConnection?: string }) {
  const [line, setLine] = useState('')
  useEffect(() => {
    let active = true
    void crewPeople({ project: projectId, ...(sshConnection ? { sshConnection } : {}) }).then(data => { if (active) setLine(data.blocked || '') }).catch(() => {})
    return () => { active = false }
  }, [projectId, sshConnection])
  return line ? <p className="text-xs text-muted-foreground opacity-80">{line}</p> : null
}

type JoinableTeam = {
  project_id: string
  name: string
  owner_name: string
  server_id: string
  server_name: string
  invited: boolean
  invite?: TeamInvite
}

/** Join an existing Team (or accept a Team invite) by Team name,
 * never by ID (#6402). Picks New folder (~/AgentWorks/<Team>), Choose a folder, or Decline,
 * and shows the single plain move notice when replacing another machine's working copy. */
function JoinTeamCard({
  projectId,
  sshConnectionId,
  machineName,
  servers,
  onJoined,
}: {
  projectId: string
  sshConnectionId?: string
  machineName: string
  servers: { id: string; name: string }[]
  onJoined?: () => void
}) {
  const local = !sshConnectionId
  const [canLink, setCanLink] = useState(false)
  const [unavailable, setUnavailable] = useState(false)
  const [attempt, retry] = useState(0)
  const [items, setItems] = useState<JoinableTeam[]>([])
  const [loading, setLoading] = useState(true)
  const [selected, setSelected] = useState<JoinableTeam | null>(null)
  const [defaultFolder, setDefaultFolder] = useState('')
  const [moveNotice, setMoveNotice] = useState('')
  const [customOpen, setCustomOpen] = useState(false)
  const [customPath, setCustomPath] = useState('')
  const [preview, setPreview] = useState<TeamJoinPreview | null>(null)
  const [busy, setBusy] = useState(false)
  const [receipt, setReceipt] = useState<{ notice: string; moveNotice?: string } | null>(null)
  const [error, setError] = useState('')
  const serverKey = servers.map(s => s.id).join(',')

  useEffect(() => {
    let active = true
    setLoading(true)
    const load = async () => {
      let failed = false
      const base = getDesktopApiBaseUrl() + (sshConnectionId ? '/api/connections/' + encodeURIComponent(sshConnectionId) : '')
      const found: JoinableTeam[] = []
      await Promise.all(servers.map(async server => {
        try {
          const response = await fetch(
            `${base}/api/connections/${encodeURIComponent(server.id)}/api/crew-teams`,
            { headers: { Authorization: `Bearer ${getAuthToken() || ''}` } },
          )
          if (!response.ok) { failed = true; return }
          const data = await response.json() as { teams?: Team[]; invites?: TeamInvite[] }
          for (const invite of data.invites || []) {
            if (!invite.can_add_to_mac) continue
            found.push({
              project_id: invite.project_id,
              name: invite.name,
              owner_name: invite.owner_name,
              server_id: server.id,
              server_name: server.name,
              invited: true,
              invite: { ...invite, connection: server.id },
            })
          }
          for (const team of data.teams || []) {
            if (!team.on || !team.folder_access) continue
            // Skip Teams where this person is the owner (they already have the owner copy).
            if (!team.where || found.some(entry => entry.server_id === server.id && entry.project_id === team.project_id)) continue
            found.push({
              project_id: team.project_id,
              name: team.name,
              owner_name: team.owner_name || '',
              server_id: server.id,
              server_name: server.name,
              invited: false,
            })
          }
        } catch { failed = true }
      }))
      if (active) {
        if (local) console.info('[TEAM_JOIN] event=available_teams', { project: projectId, count: found.length, ...(failed ? { reason: 'list_unavailable' } : {}) })
        setUnavailable(failed)
        setItems(found)
        setLoading(false)
      }
    }
    void load()
    return () => { active = false }
  }, [sshConnectionId, serverKey, attempt, projectId]) // eslint-disable-line react-hooks/exhaustive-deps

  const pickTeam = async (item: JoinableTeam) => {
    setSelected(item)
    setCanLink(false)
    setBusy(true)
    setDefaultFolder('')
    setMoveNotice('')
    setCustomOpen(false)
    setCustomPath('')
    setPreview(null)
    setError('')
    try {
      const data = await desktopMachineRequest<{ folder?: string; move_notice?: string; projects?: { project_id: string; can_join: boolean; reason?: string }[] }>(
        sshConnectionId,
        `/${encodeURIComponent(item.server_id)}/crew-teams/${encodeURIComponent(item.project_id)}/join?name=${encodeURIComponent(item.name)}${local ? '&projects=1' : ''}`,
        'GET',
      )
      if (local) {
        const current = data.projects?.find(project => project.project_id === projectId)
        if (!current?.can_join) setError(current?.reason || 'This project cannot join this Team.')
        else setCanLink(true)
      }
      setDefaultFolder(data.folder || '')
      setMoveNotice(data.move_notice || '')
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Could not prepare this Team folder.')
    } finally { setBusy(false) }
  }

  const checkFolder = async () => {
    if (!selected || !customPath.trim()) return
    setBusy(true); setError(''); setPreview(null)
    try {
      const data = await desktopMachineRequest<TeamJoinPreview>(
        sshConnectionId,
        `/${encodeURIComponent(selected.server_id)}/crew-teams/${encodeURIComponent(selected.project_id)}/join?name=${encodeURIComponent(selected.name)}&folder=${encodeURIComponent(customPath.trim())}`,
        'GET',
      )
      setPreview(data)
      if (data.move_notice) setMoveNotice(data.move_notice)
    } catch (e) {
      setError(e instanceof Error ? e.message : 'This folder cannot hold the Team. Choose another folder.')
    } finally {
      setBusy(false)
    }
  }

  const doJoin = async (choice: { new: true } | { folder: string } | { local_project: string }) => {
    if (!selected || busy || (local && (!canLink || !('local_project' in choice) || choice.local_project !== projectId))) return
    setBusy(true); setError('')
    try {
      const result = await desktopMachineRequest<{ project_id: string; notice?: string; move_notice?: string }>(
        sshConnectionId,
        `/${encodeURIComponent(selected.server_id)}/crew-teams/${encodeURIComponent(selected.project_id)}/join`,
        'POST',
        choice,
      )
      setReceipt({ notice: result.notice || `Joined ${selected.name} on ${machineName}.`, moveNotice: result.move_notice || moveNotice || undefined })
      setItems(current => current.filter(entry => !(entry.project_id === selected.project_id && entry.server_id === selected.server_id)))
      setSelected(null)
      teamChanged()
      onJoined?.()
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Could not join this Team. Try again.')
    } finally {
      setBusy(false)
    }
  }

  const doDecline = async (item: JoinableTeam) => {
    if (!item.invite) return
    setBusy(true); setError('')
    try {
      await answerTeamInvite(item.invite, false, sshConnectionId)
      setItems(current => current.filter(entry => !(entry.project_id === item.project_id && entry.server_id === item.server_id)))
      if (selected?.project_id === item.project_id && selected.server_id === item.server_id) setSelected(null)
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Could not decline invite.')
    } finally {
      setBusy(false)
    }
  }

  if (loading && !receipt) return local ? <p role="status" className="text-xs text-muted-foreground">Checking for Teams…</p> : null
  if (!local && !items.length && !receipt) return null
  const title = local ? 'Join an existing Team' : 'Join a Team on ' + machineName

  return <section aria-label={title} className={card}>
    <div className="flex items-center gap-2">
      {!local && <Terminal aria-hidden="true" className="h-3.5 w-3.5 text-muted-foreground" />}
      <h3 className="flex-1 font-semibold">{title}</h3>
    </div>
    {local && !receipt && !selected && (unavailable
      ? <p className="text-xs text-muted-foreground">Couldn’t check every server. <button className="text-primary underline" onClick={() => retry(n => n + 1)}>Try again</button></p>
      : !items.length && <p className="text-xs text-muted-foreground">No Teams available to join. Ask a teammate to invite you.</p>)}
    {receipt && <div role="status" className="space-y-1 rounded-lg border border-emerald-500/30 bg-emerald-500/10 px-3 py-2 text-xs">
      <p className="font-medium text-foreground">{receipt.notice}</p>
      {receipt.moveNotice && <p className="text-muted-foreground">{receipt.moveNotice}</p>}
    </div>}
    {!selected && items.length > 0 && <div className="space-y-1.5">
      {items.map(item => <div key={`${item.server_id}:${item.project_id}`} className="flex items-center gap-2 rounded-lg border border-border px-3 py-2 text-xs">
        <div className="min-w-0 flex-1">
          <p className="truncate font-medium text-foreground">{item.name}{item.invited ? ' · Invited' : ''}</p>
          <p className="truncate text-muted-foreground">{item.owner_name ? `${item.owner_name} · ` : ''}{item.server_name}</p>
        </div>
        <Button size="sm" variant="outline" disabled={busy} onClick={() => void pickTeam(item)}>{local ? 'Review' : 'Join on ' + machineName}</Button>
        {!local && item.invited && <button type="button" disabled={busy} onClick={() => void doDecline(item)} className="shrink-0 text-xs text-muted-foreground hover:text-destructive">Decline</button>}
      </div>)}
    </div>}
    {selected && <div className="space-y-2.5 rounded-lg border border-border bg-muted/30 p-3 text-xs">
      <div className="flex items-center gap-2">
        <p className="min-w-0 flex-1 font-medium text-foreground">{local ? 'Join ' + selected.name + ' with this project?' : 'Where should ' + selected.name + ' live on ' + machineName + '?'}</p>
        <button type="button" disabled={busy} onClick={() => { setSelected(null); setError('') }} className="text-muted-foreground hover:text-foreground">Back</button>
      </div>
      {moveNotice && <p role="note" className="rounded-md bg-muted px-2.5 py-1.5 text-xs text-muted-foreground">{moveNotice}</p>}
      {local ? <>
        <p className="text-muted-foreground">Your existing chats stay private. This project will use the Team’s shared folders and instructions.</p>
        <Button size="sm" disabled={busy || !canLink} onClick={() => void doJoin({ local_project: projectId })}>Join Team</Button>
      </> : preview ? <div className="space-y-2">
        <p>{preview.confirm}</p>
        <p className="truncate font-mono text-[11px] text-muted-foreground" title={preview.folder}>{preview.folder}</p>
        <div className="flex flex-wrap items-center gap-2">
          <Button size="sm" disabled={busy} onClick={() => void doJoin({ folder: preview.folder })}>{preview.use}</Button>
          <button type="button" disabled={busy} onClick={() => setPreview(null)} className="text-muted-foreground hover:text-foreground">Choose another folder</button>
        </div>
      </div> : <>
        <div className="flex flex-wrap items-center gap-2">
          <button type="button" disabled={busy || !defaultFolder} onClick={() => void doJoin({ new: true })} className="flex flex-col items-start rounded-md border border-primary bg-background px-2.5 py-1.5 text-left disabled:opacity-50">
            <span className="font-medium">New folder</span>
            <span className="font-mono text-[11px] text-muted-foreground">{defaultFolder || 'Checking…'}</span>
          </button>
          <button type="button" disabled={busy} onClick={() => setCustomOpen(v => !v)} className="flex flex-col items-start rounded-md border border-border bg-background px-2.5 py-1.5 text-left disabled:opacity-50">
            <span className="font-medium">Choose a folder…</span>
            <span className="text-[11px] text-muted-foreground">a project you already have, or any folder on {machineName}</span>
          </button>
          {selected.invited && <button type="button" disabled={busy} onClick={() => void doDecline(selected)} className="ml-auto text-muted-foreground hover:text-destructive">Decline</button>}
        </div>
        {customOpen && <form className="flex flex-wrap items-center gap-2" onSubmit={e => { e.preventDefault(); void checkFolder() }}>
          <input type="text" value={customPath} onChange={e => setCustomPath(e.target.value)} placeholder={`/home/user/projects/${selected.name.toLowerCase().replace(/\s+/g, '-')}`} aria-label={`Folder path on ${machineName}`}
            className="min-w-48 flex-1 rounded-md border border-border bg-background px-2.5 py-1 font-mono text-xs" />
          <Button size="sm" type="submit" disabled={busy || !customPath.trim()}>Check folder</Button>
        </form>}
      </>}
    </div>}
    {error && <p role="alert" className="text-xs text-destructive">{error}</p>}
  </section>
}

/** A confirm box the server writes (owner, 8 Dec, approved mockup "team-people-simple-mockup"): its title, what
 * happens, what stays, and the one button that does it. Nothing is saved until that button. */
export function TeamConfirmDialog({ confirm, saving, error, onCancel, onConfirm, children }: { confirm: TeamConfirm; saving: boolean; error: string; onCancel: () => void; onConfirm: () => void; children?: ReactNode }) {
  useEffect(() => {
    const key = (event: KeyboardEvent) => { if (event.key === 'Escape' && !saving) onCancel() }
    document.addEventListener('keydown', key)
    return () => document.removeEventListener('keydown', key)
  }, [saving, onCancel])
  const label = 'mb-1.5 mt-3.5 text-[11px] font-semibold uppercase tracking-wide text-muted-foreground'
  return <ModalPortal>
    <div className="fixed inset-0 z-[10000] flex items-center justify-center bg-black/50 p-4" onClick={() => { if (!saving) onCancel() }}>
      <div data-theme-surface="dialog" role="dialog" aria-modal="true" aria-label={confirm.title} onClick={event => event.stopPropagation()}
        style={{ width: '28rem', maxWidth: 'calc(100vw - 2rem)', maxHeight: 'calc(100vh - 2rem)' }}
        className="min-w-0 overflow-y-auto break-words rounded-xl border border-border bg-surface-panel p-5 text-sm shadow-md">
        <div className="flex items-start gap-2">
          <h3 className="flex-1 text-[15px] font-semibold">{confirm.title}</h3>
          <button type="button" aria-label="Close" disabled={saving} onClick={onCancel} className="rounded p-1 text-muted-foreground hover:bg-muted"><X className="h-4 w-4" /></button>
        </div>
        {confirm.happens.length > 0 && <>
          <p className={label}>What happens</p>
          <ul className="list-disc space-y-1 pl-5 text-[13px]">{confirm.happens.map(line => <li key={line}>{line}</li>)}</ul>
        </>}
        {confirm.stays.length > 0 && <>
          <p className={label}>What stays</p>
          <ul className="list-disc space-y-1 pl-5 text-[13px] text-emerald-700 dark:text-emerald-400">{confirm.stays.map(line => <li key={line}>{line}</li>)}</ul>
        </>}
        {children}
        {error && <p role="alert" className="mt-3.5 text-xs text-destructive">{error}</p>}
        <div className="mt-4 flex justify-end gap-2">
          <Button variant="outline" size="sm" disabled={saving} onClick={onCancel}>Cancel</Button>
          <Button size="sm" variant={confirm.button === 'Invite' || confirm.button === 'Make co-owner' || confirm.button === 'Add Team' ? 'default' : 'destructive'} disabled={saving} onClick={onConfirm}>{saving && <Loader2 aria-label="Saving" className="animate-spin" />}{confirm.button}</Button>
        </div>
      </div>
    </div>
  </ModalPortal>
}

type PeopleAsk = { person: string; level: CrewPeopleChange['level']; team?: string; preview: TeamConfirm }

/** One People change: first the server's box (what happens, what stays); only its button saves it. */
function usePeopleChange(target: TeamTarget, onApplied: (view?: CrewPeopleView) => void, beforeApplied?: (ask: PeopleAsk) => Promise<string>) {
  const [note, setNote] = useState('')
  const [ask, setAsk] = useState<PeopleAsk>()
  const [askError, setAskError] = useState('')
  const saving = useSave()
  const { run } = saving
  const propose = (person: string, to: CrewPeopleChange['level'], team?: string) => run(`change:${person || team}`, async () => {
    setNote(''); setAskError('')
    const reply = await changeCrewPerson(target, { person, level: to, ...(team ? { team } : {}) })
    if (reply.confirm_needed && reply.preview) setAsk({ person, level: to, team, preview: reply.preview })
    else { setNote(reply.note || ''); if (reply.view) onApplied(reply.view) }
  })
  // A Member's locked files save at once: the list itself is what the owner reviews.
  const setFiles = (person: string, paths: string[]) => run(`change:${person}`, async () => {
    setNote('')
    const reply = await changeCrewPerson(target, { person, level: 'files', locked_paths: paths, confirm: true })
    setNote(reply.note || 'Saved.')
    if (reply.view) onApplied(reply.view)
  })
  const apply = () => run('confirm', async () => {
    if (!ask) return
    setAskError('')
    try {
      const reply = await changeCrewPerson(target, { person: ask.person, level: ask.level, ...(ask.team ? { team: ask.team } : {}), confirm: true })
      // An invite also saves the inviter's "Share your agents" ticks; a refused share shows as the note.
      const shareFailure = beforeApplied ? await beforeApplied(ask) : ''
      setAsk(undefined); setNote(shareFailure || reply.note || ''); onApplied(reply.view)
    } catch (cause) {
      setAskError(teamFailure(cause).message)
    }
  })
  const cancel = () => { setAsk(undefined); setAskError('') }
  return { ...saving, note, setNote, ask, askError, propose, setFiles, apply, cancel }
}

/** The People list the server writes, re-read whenever the Team changes, including a teammate's change made
 * elsewhere (an accepted invite, #3111): the same live refresh and fallback read as the Team panel. */
function usePeopleView(target: TeamTarget, onError: (message: string) => void, enabled = true) {
  const [people, setPeople] = useState<CrewPeopleView>()
  const reload = useRef(() => {})
  useEffect(() => {
    if (!enabled || !target.project) return
    let active = true
    const load = () => void crewPeople(target).then(data => { if (active) setPeople(data) }).catch(e => { if (active) onError(teamFailure(e).message) })
    reload.current = load
    load()
    window.addEventListener('agentworks:team-updated', load)
    return () => { active = false; reload.current = () => {}; window.removeEventListener('agentworks:team-updated', load) }
  }, [target.project, target.connection, enabled]) // eslint-disable-line react-hooks/exhaustive-deps
  useLiveRefetch(() => reload.current(), { kinds: ['crew_panel'], project: target.project, scopeKey: `${target.connection || ''}:${target.project}`, fallbackMs: 15000, safetyMs: 60000, minIntervalMs: 3000 })
  return [people, setPeople] as const
}

/** The company's people, read once the "Add a person" box opens. */
function useCompanyDirectory(target: TeamTarget, open: boolean, onError: (message: string) => void) {
  const [directory, setDirectory] = useState<Person[]>([])
  useEffect(() => {
    if (!open) return
    let active = true
    const read = async () => {
      if (!target.connection) return (await api.get<{ users: Person[] }>('/api/users/directory', { skipSessionContext: true })).data
      const response = await fetch(`${getDesktopApiBaseUrl()}/api/connections/${encodeURIComponent(target.connection)}/api/users/directory`, { headers: { Authorization: `Bearer ${getAuthToken() || ''}` } })
      if (!response.ok) throw new Error('The company directory is unavailable.')
      return response.json() as Promise<{ users: Person[] }>
    }
    void read().then(data => { if (active) setDirectory(data.users || []) }).catch(e => { if (active) onError(teamError(e)) })
    return () => { active = false }
  }, [open, target.connection, target.project]) // eslint-disable-line react-hooks/exhaustive-deps
  return directory
}

/** One person: name, note, whether they are active, and the row's one button (Remove or Cancel invite) when the server offers it. */
function PersonLine({ connection, person, activity, pending, closed, onAction, onPerson }: { onPerson?: (id: string) => void; connection?: string; person: CrewPeoplePerson; activity?: TeamTabPerson; pending: string; closed: boolean; onAction: (action: CrewPeopleAction) => void }) {
  const saving = pending === `change:${person.user_id}`
  return <div className={`flex items-center gap-2 py-2 ${saving ? 'opacity-60' : ''}`}>
    <Avatar {...person} name={person.name} connection={connection} className="h-[22px] w-[22px] text-[11px]" />
    <span className="min-w-0 flex-1">
      <span className="block [overflow-wrap:anywhere]">{onPerson && activity && activity.note !== 'invited'
        ? <button type="button" aria-label={`Show ${person.name}'s agents`} className="text-left font-medium hover:text-primary hover:underline" onClick={() => onPerson(person.user_id)}>{person.name}<ChevronRight aria-hidden="true" className="inline h-3 w-3" /></button>
        : person.name}{person.owner && <span className="ml-1.5 rounded-full border border-border px-1.5 py-0.5 text-[10px] text-muted-foreground">Owner</span>}{person.role === 'co_owner' && <span className="ml-1.5 rounded-full border border-primary/40 px-1.5 py-0.5 text-[10px] text-primary">Co-owner</span>}{!person.owner && person.role === 'member' && <span className="ml-1.5 rounded-full border border-border px-1.5 py-0.5 text-[10px] text-muted-foreground">Member</span>}{person.you && <span className="text-muted-foreground"> · you</span>}</span>
      {person.note && <span className="block text-xs text-muted-foreground">{person.note}</span>}
      {/* Where they are and when (owner, 13 Nov): shown as text, not only as the dot's tooltip. */}
      {activity?.active_label && <span className="block [overflow-wrap:anywhere] text-xs text-muted-foreground">{activity.active_label}</span>}
    </span>
    {activity && <Dot on={activity.active} />}
    <Saving on={saving}>{null}</Saving>
    <PersonMenu person={person} connection={connection} pending={pending} closed={closed} onAction={onAction} />
  </div>
}

/** A person's ••• menu: the changes the server offers on them, and Change photo on your own row. */
function PersonMenu({ person, connection, pending, closed, onAction }: { person: CrewPeoplePerson; connection?: string; pending: string; closed: boolean; onAction: (action: CrewPeopleAction) => void }) {
  const [photo, setPhoto] = useState(false)
  return <>
    {(person.you || (!!person.actions?.length && !closed)) && <DropdownMenu.Root>
      <DropdownMenu.Trigger aria-label={`Actions for ${person.name}`} className="shrink-0 whitespace-nowrap rounded-md px-1 py-1 text-xs leading-none hover:bg-muted">•••</DropdownMenu.Trigger>
      <DropdownMenu.Portal>
        <DropdownMenu.Content align="end" sideOffset={4} collisionPadding={8}
          className="z-[9999] rounded-lg border border-border bg-background p-1 text-sm text-foreground shadow-lg">
          {person.you && <DropdownMenu.Item className="cursor-pointer rounded-md px-3 py-2 outline-none focus:bg-muted" onSelect={() => setPhoto(true)}>Change photo</DropdownMenu.Item>}
          {!closed && person.actions?.map(action => <DropdownMenu.Item key={action.level} disabled={Boolean(pending)} onSelect={() => onAction(action)}
            className={`cursor-pointer rounded-md px-3 py-2 outline-none focus:bg-muted data-[disabled]:opacity-50 ${action.danger ? 'text-destructive' : ''}`}>{action.label}</DropdownMenu.Item>)}
        </DropdownMenu.Content>
      </DropdownMenu.Portal>
    </DropdownMenu.Root>}
    {photo && <ProfilePhotoDialog connection={connection} onClose={() => setPhoto(false)} />}
  </>
}

/** A person's actions inside their open row in the People list (#8102, #8609): existing server-permitted role
 * changes (Make co-owner / Make member) stand out next to their current role, followed by other actions and Change photo. */
function PersonActions({ person, connection, pending, closed, onAction }: { person: CrewPeoplePerson; connection?: string; pending: string; closed: boolean; onAction: (action: CrewPeopleAction) => void }) {
  const [photo, setPhoto] = useState(false)
  const actions = closed ? [] : person.actions || []
  const roleActions = actions.filter(action => action.level === 'co_owner' || action.level === 'member')
  const otherActions = actions.filter(action => action.level !== 'co_owner' && action.level !== 'member')
  if (!person.you && !actions.length) return null
  const saving = pending === `change:${person.user_id}`
  const roleWord = person.owner || person.role === 'owner' ? 'Owner' : person.role === 'co_owner' ? 'Co-owner' : 'Member'
  return <div className={`space-y-1 px-1.5 pt-1 text-[11px] ${saving ? 'opacity-60' : ''}`}>
    {roleActions.length > 0 && <div className="flex flex-wrap items-center gap-1.5">
      <span className="text-muted-foreground">Role: <span className="font-medium text-foreground">{roleWord}</span></span>
      {roleActions.map(action => <button key={action.level} type="button" disabled={Boolean(pending)} onClick={() => onAction(action)}
        title={`Change ${person.name}'s role (${action.label})`}
        className="rounded-md border border-primary/40 bg-primary/5 px-2 py-0.5 font-medium text-foreground hover:bg-primary/15 disabled:opacity-50">{action.label}</button>)}
    </div>}
    {(person.you || otherActions.length > 0) && <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
      {person.you && <button type="button" className="text-muted-foreground hover:text-foreground hover:underline" onClick={() => setPhoto(true)}>Change photo</button>}
      {/* Plain small buttons; a removal turns red only on hover and always asks first in the server's confirm box (owner, 15 Dec 12:29). */}
      {otherActions.map(action => <button key={action.level} type="button" disabled={Boolean(pending)} onClick={() => onAction(action)} title={action.danger ? `${action.label} ${person.name} from this project` : undefined}
        className={`rounded-md border border-border px-2 py-0.5 text-muted-foreground disabled:opacity-50 ${action.danger ? 'hover:border-destructive/60 hover:text-destructive' : 'hover:bg-muted hover:text-foreground'}`}>{action.label}</button>)}
    </div>}
    {photo && <ProfilePhotoDialog connection={connection} onClose={() => setPhoto(false)} />}
  </div>
}

/** A Team's ••• in the People list: Remove the Team, when the server allows it. */
function TeamRowMenu({ team, pending, onRemove }: { team: CrewPeopleTeam; pending: string; onRemove: () => void }) {
  if (!team.can_remove) return null
  return <DropdownMenu.Root>
    <DropdownMenu.Trigger aria-label={`Actions for the ${team.name} Team`} className="shrink-0 whitespace-nowrap rounded-md px-1 py-1 text-xs leading-none hover:bg-muted">•••</DropdownMenu.Trigger>
    <DropdownMenu.Portal>
      <DropdownMenu.Content align="end" sideOffset={4} collisionPadding={8} className="z-[9999] rounded-lg border border-border bg-background p-1 text-sm text-foreground shadow-lg">
        <DropdownMenu.Item disabled={Boolean(pending)} onSelect={onRemove} className="cursor-pointer rounded-md px-3 py-2 text-destructive outline-none focus:bg-muted data-[disabled]:opacity-50">Remove the {team.name} Team</DropdownMenu.Item>
      </DropdownMenu.Content>
    </DropdownMenu.Portal>
  </DropdownMenu.Root>
}

function ProfilePhotoDialog({ connection, onClose }: { connection?: string; onClose: () => void }) {
  return <ModalPortal>
    <div className="fixed inset-0 z-[10000] flex items-center justify-center bg-overlay/50 p-4" onClick={onClose}>
      <div data-theme-surface="dialog" role="dialog" aria-modal="true" aria-label="Your photo" onClick={event => event.stopPropagation()}
        style={{ width: '32rem', maxWidth: 'calc(100vw - 2rem)', maxHeight: 'calc(100vh - 2rem)' }}
        className="min-w-0 overflow-y-auto rounded-xl border border-border bg-surface-panel p-5 text-sm shadow-md">
        <div className="mb-3 flex items-start gap-2">
          <h3 className="flex-1 text-[15px] font-semibold">Your photo</h3>
          <button type="button" aria-label="Close" onClick={onClose} className="rounded p-1 text-muted-foreground hover:bg-muted"><X className="h-4 w-4" /></button>
        </div>
        <ProfileSettings connection={connection} />
      </div>
    </div>
  </ModalPortal>
}

/** The "Add a person" box: find someone in the company, then ask. Where company Teams are on (#8127) it also holds the
 * Teams already in the project (linked), each with Remove, so the list itself shows only people with Team tags. */
function AddPerson({ target, pending, known, onPick, teams = [], onPickTeam, linked = [], orTeam = false, onEditTeam, onRemoveTeam }: { onEditTeam?: (team: CrewPeopleTeam) => void; target: TeamTarget; pending: string; known: Set<string>; onPick: (id: string) => void; teams?: CrewPeopleTeam[]; onPickTeam?: (id: string) => void; linked?: CrewPeopleTeam[]; orTeam?: boolean; onRemoveTeam?: (id: string) => void }) {
  const [adding, setAdding] = useState(false)
  const [search, setSearch] = useState('')
  const [failure, setFailure] = useState('')
  const directory = useCompanyDirectory(target, adding, setFailure)
  const pick = (id: string) => { setAdding(false); setSearch(''); onPick(id) }
  const pickTeam = (team: CrewPeopleTeam) => { setAdding(false); setSearch(''); if (team.company && onEditTeam) onEditTeam(team); else onPickTeam?.(team.team_id) }
  const removeTeam = (id: string) => { setAdding(false); setSearch(''); onRemoveTeam?.(id) }
  const withTeams = orTeam || teams.length > 0
  // Server-offered Teams (#8127, #8492) are listed first so a whole Team is one pick.
  const matching = teams.filter(team => `${team.name} ${team.owner || ''}`.toLowerCase().includes(search.toLowerCase()))
  const editable = linked.filter(t => t.company && t.can_remove && onEditTeam)
  const remaining = linked.filter(t => !editable.includes(t))
  return <>
    {editable.map(team => <div key={team.team_id} className="flex items-center gap-2 rounded-xl border border-border px-3 py-2 text-xs">
      <span className="min-w-0 flex-1"><strong className="block truncate">{team.name}</strong>
        <span className="text-muted-foreground">{team.selected ? team.people + ' selected · Added directly' : 'Everyone · ' + team.people + (team.people === 1 ? ' person' : ' people')}</span>
      </span>
      <button type="button" disabled={Boolean(pending)} onClick={() => pickTeam(team)} className="shrink-0 text-primary hover:underline">Edit access</button>
    </div>)}
    <span className="inline-flex items-center gap-2"><button type="button" disabled={Boolean(pending)} onClick={() => setAdding(!adding)} className="rounded-full border border-dashed border-border px-3 py-1 text-xs hover:bg-muted">{withTeams ? '+ Add a person or Team' : '+ Add a person'}</button></span>
    {adding && <div className="rounded-xl border border-border bg-popover">
      <input aria-label="Find a person" placeholder={withTeams ? 'Find a person or Team…' : 'Find a person…'} className="w-full border-b border-border bg-transparent px-3 py-2 text-xs" value={search} onChange={e => setSearch(e.target.value)} />
      {remaining.length > 0 && <div className="border-b border-border py-1">{remaining.map(team => <div key={team.team_id} className="flex items-center gap-2 px-3 py-1.5 text-xs">
        <span className="min-w-0 flex-1 truncate">{team.name} · {team.selected ? team.people + ' selected' : 'in this project'}</span>
        {team.can_remove && <button type="button" disabled={Boolean(pending)} onClick={() => removeTeam(team.team_id)} className="shrink-0 text-destructive hover:underline disabled:opacity-50">Remove</button>}
      </div>)}</div>}
      <div className="max-h-48 overflow-auto">{matching.map(team => <button key={team.team_id} type="button" disabled={Boolean(pending)} onClick={() => pickTeam(team)} className="flex w-full items-center gap-2 px-3 py-2 text-left text-xs hover:bg-muted"><span className="rounded-full bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground">Team</span>{team.name}{!team.company && team.owner ? ` · ${team.owner}'s Team` : ''} · {team.people} {team.people === 1 ? 'person' : 'people'}</button>)}{directory.filter(p => !known.has(p.id) && `${p.username} ${p.email || ''}`.toLowerCase().includes(search.toLowerCase())).map(p => <button key={p.id} type="button" disabled={Boolean(pending)} onClick={() => pick(p.id)} className="flex w-full items-center gap-2 px-3 py-2 text-left text-xs hover:bg-muted"><Avatar {...p} name={p.username} connection={target.connection} />{shortName(p.username)}</button>)}</div>
      {failure && <p role="alert" className="px-3 py-2 text-xs text-destructive">{failure}</p>}
    </div>}
  </>
}

/** The files one Member can't change, besides the ones no Member changes (an online project's owner and co-owners set it). */
function LockedFilesDialog({ person, alwaysLocked, saving, onCancel, onSave }: { person: CrewPeoplePerson; alwaysLocked: string[]; saving: boolean; onCancel: () => void; onSave: (paths: string[]) => void }) {
  const [text, setText] = useState((person.locked_paths || []).join('\n'))
  return <ModalPortal>
    <div className="fixed inset-0 z-[10000] flex items-center justify-center bg-overlay/50 p-4" onClick={onCancel}>
      <div role="dialog" aria-modal="true" aria-label={`Files ${person.name} can't change`} onClick={event => event.stopPropagation()} className="w-full max-w-md space-y-3 rounded-xl border border-border bg-card p-5 text-sm shadow-md">
        <h3 className="text-[15px] font-semibold">Files {person.name} can't change</h3>
        {alwaysLocked.length > 0 && <p className="text-xs text-muted-foreground">No Member changes {alwaysLocked.join(', ')}.</p>}
        <label className="block text-xs font-medium">Also these, one file or folder per line<textarea aria-label="Locked files" value={text} onChange={event => setText(event.target.value)} rows={5} placeholder="briefs/" className="mt-1 w-full rounded-md border border-border bg-background px-2 py-1.5 font-mono text-xs" /></label>
        <div className="flex justify-end gap-2">
          <Button variant="outline" size="sm" disabled={saving} onClick={onCancel}>Cancel</Button>
          <Button size="sm" disabled={saving} onClick={() => onSave(text.split('\n').map(line => line.trim()).filter(Boolean))}>Save</Button>
        </div>
      </div>
    </div>
  </ModalPortal>
}

/** An online project's People list where its Team tab can't be read (#7981): the same card, from the project alone. */
export function OnlinePeople({ projectId }: { projectId: string }) {
  return <PeopleCard target={onlineTeamTarget(projectId)} projectId={projectId} onPerson={() => undefined} />
}

/** The one People list (#7981): its rows as the server's /people writes them, each person's ••• menu, and its end (the
 * Teams in the project, Add a person or Team, and the boxes a change opens). The Team panel's roster
 * shows these rows in the side panel and the Team tab; the People card shows them where there is no roster. */
function usePeopleList(target: TeamTarget | null | undefined, view: TeamTabView | undefined, enabled: boolean) {
  const at: TeamTarget = target || { project: '' }
  // Inviting someone lists the inviter's agents here, all ticked (owner, 12 Dec, #7510). An online project's agents
  // follow the project (#7878), so there is nothing to tick there.
  const shares = useInviteShareTicks(shareableAgents(view?.agents || []))
  const [online, setOnline] = useState(false)
  const setPeopleRef = useRef<(view: CrewPeopleView) => void>(() => {})
  const change = usePeopleChange(at, next => { if (next) setPeopleRef.current(next) }, ask => ask.level === 'works' && !online ? applyInviteShares(at, shares.agents, shares.ticked) : Promise.resolve(''))
  const { pending, error, setError, note, ask, askError, propose, setFiles, apply, cancel } = change
  const [people, setPeople] = usePeopleView(at, setError, enabled && !!target)
  setPeopleRef.current = setPeople
  useEffect(() => setOnline(people?.kind === 'server'), [people?.kind])
  const [files, setFilesFor] = useState<CrewPeoplePerson>()
  const [selection, setSelection] = useState<{ team: CrewPeopleTeam; scope: string }>()
  const scope = JSON.stringify([at.project, at.connection, at.localProject, at.sshConnection, at.folderId])
  const everyone = people ? [people.owner, ...people.people] : []
  const known = new Set(everyone.map(person => person.user_id))
  const closed = Boolean(people?.blocked)
  const onAction = (person: CrewPeoplePerson) => (action: CrewPeopleAction) => { if (action.level === 'files') setFilesFor(person); else void propose(person.user_id, action.level) }
  const menu = (person: CrewPeoplePerson) => <PersonActions person={person} connection={at.connection} pending={pending} closed={closed} onAction={onAction(person)} />
  const teamMenu = (team: CrewPeopleTeam) => <TeamRowMenu team={team} pending={pending} onRemove={() => void propose('', 'team_remove', team.team_id)} />
  const addableTeams = [
    ...(people?.team_choices || []).filter(item => item.company),
    ...(people?.team_choices || []).filter(item => !item.company),
  ]
  const footer = <div className="space-y-2">
    {note && <p className="text-xs text-muted-foreground">{note}</p>}
    {people?.blocked && <p className="text-xs text-muted-foreground">{people.blocked}</p>}
    {/* The approved Team panel (#8102, #8492): one + Add a person or Team control holds both company Teams and eligible Teams you're in. */}
    {people?.can_add && !closed && <AddPerson target={at} onEditTeam={people.team_selection ? team => setSelection({ team, scope }) : undefined} pending={pending} known={known} onPick={id => void propose(id, 'works')} teams={addableTeams} onPickTeam={id => void propose('', 'team_add', id)}
      linked={people.company_teams ? people.teams || [] : []} orTeam={Boolean(people.company_teams && people.teams?.length)} onRemoveTeam={id => void propose('', 'team_remove', id)} />}
    {selection?.scope === scope && people?.team_selection && <ProjectTeamSelectionDialog key={scope} target={at} team={selection.team} close={() => setSelection(undefined)}
      saved={(view, message) => { setSelection(undefined); change.setNote(message); if (view) setPeople(view) }} />}
    {files && <LockedFilesDialog person={files} alwaysLocked={people?.always_locked || []} saving={pending === `change:${files.user_id}`} onCancel={() => setFilesFor(undefined)} onSave={paths => { void setFiles(files.user_id, paths); setFilesFor(undefined) }} />}
    {error && <p role="alert" className="text-xs text-destructive">{error}</p>}
    {ask && <TeamConfirmDialog confirm={ask.preview} saving={pending === 'confirm'} error={askError} onCancel={cancel} onConfirm={() => void apply()}>
      {ask.level === 'works' && !online && <InviteShareList agents={shares.agents} ticked={shares.ticked} toggle={shares.toggle} disabled={pending === 'confirm'} />}
    </TeamConfirmDialog>}
  </div>
  const slot: PeopleListSlot | undefined = people ? { people: everyone, menu, teams: people.teams || [], teamMenu, footer, companyTeams: Boolean(people.company_teams) } : undefined
  return { slot, people, change, online, everyone, closed, onAction }
}

/** The People card where there is no roster (a stopped Team, or an online project's own page): the same rows and end. */
function PeopleCard({ view, target, projectId, onPerson }: { onPerson: (id: string) => void; view?: TeamTabView; target: TeamTarget; projectId: string }) {
  const team = view?.team
  const list = usePeopleList(target, view, true)
  const { people, online, everyone, closed, onAction } = list
  const { pending, run, setNote } = list.change
  const start = () => run('team', async () => {
    setNote('')
    // The owner's own Mac app switches through its Mac, which applies the record at once.
    await switchTeam(target, true, Boolean(view?.can_switch && target.localProject))
  })
  const live = (id: string) => view?.people.find(person => person.user_id === id)
  return <section aria-label="People" className={card}>
    <div className="flex items-center gap-2">
      <h3 className="flex-1 font-semibold">People</h3>
      <AskButton projectId={projectId} card="team" />
    </div>
    {team && !team.on && !online && !people?.company_teams && <div className="space-y-2">
      <p className="text-xs text-muted-foreground">The Team is stopped. Only you work here.</p>
      {view?.can_switch && <Button size="sm" variant="outline" disabled={Boolean(pending)} onClick={() => void start()}><Saving on={pending === 'team'}>{null}</Saving>Start Team</Button>}
    </div>}
    {people && <>
      {people.intro && <p className="text-xs text-muted-foreground">{people.intro}</p>}
      <div className={`divide-y divide-border ${closed ? 'opacity-60' : ''}`}>{list.slot?.teams.map(item => <div key={item.team_id} className="flex items-center gap-2 py-2 text-xs">
        <span className="min-w-0 flex-1 truncate"><span className="font-medium">{item.name} Team</span><span className="text-muted-foreground"> · {item.people} {item.people === 1 ? 'person' : 'people'}</span></span>
        {list.slot?.teamMenu(item)}
      </div>)}{everyone.map(person => <PersonLine onPerson={team?.on ? onPerson : undefined} connection={target.connection} key={person.user_id} person={person} activity={live(person.user_id)} pending={pending} closed={closed}
        onAction={onAction(person)} />)}</div>
    </>}
    {list.slot?.footer}
  </section>
}

function FolderRow({ folder, projectId, target, canRemove, saving, disabled, onRemove }: { folder: string; projectId: string; target: TeamTarget; canRemove: boolean; saving: boolean; disabled: boolean; onRemove: () => void }) {
  const size = useFolderSize(target, `path=${encodeURIComponent(folder)}`)
  return <div className={`flex items-center gap-2 rounded-lg border border-border px-2 py-1.5 text-xs ${saving ? 'opacity-60' : ''}`}>
    <button type="button" onClick={() => openCrewFilesFolder(projectId, folder)} title={`Open ${folder}/ in Files`} className="flex min-w-0 flex-1 items-center gap-2 text-left hover:text-primary">
      <Folder className="h-3.5 w-3.5 shrink-0 text-amber-500" /><span className="min-w-0 flex-1 truncate">{folder}/</span>
    </button>
    <span className="text-muted-foreground">{sizeLine(size)}</span>
    {canRemove && <Saving on={saving}><button type="button" disabled={disabled} aria-label={`Stop sharing ${folder}/`} title="Stop sharing this folder" onClick={onRemove} className="rounded p-1 hover:bg-muted"><X className="h-3 w-3" /></button></Saving>}
  </div>
}

/** "They work in: docs/ · change" (owner, 9 Nov mock): the shared folders in one line; clicking a folder opens it in Files (#5576); change opens the folder card.
 * While the only one is the default team/ folder the line is not shown (owner, 7 Dec): just "Share a folder", which opens the same card. */
function FolderLine({ view, target, projectId }: { view: TeamTabView; target: TeamTarget; projectId: string }) {
  const [open, setOpen] = useState(false)
  const folders = view.team.folder.folders || []
  const onlyDefault = folders.length === 1 && folders[0].path === DEFAULT_TEAM_FOLDER
  if (onlyDefault) return <div className="space-y-2">
    <p className="px-1 text-xs"><button type="button" aria-expanded={open} onClick={() => setOpen(!open)} className="text-primary hover:underline">{open ? 'Done' : 'Share a folder'}</button></p>
    {open && <SharesCard view={view} target={target} projectId={projectId} />}
  </div>
  return <div className="space-y-2">
    <p className="px-1 text-xs text-muted-foreground">They work in: {folders.length ? folders.map((item, i) => <span key={item.path}>{i > 0 && ', '}<button type="button" onClick={() => openCrewFilesFolder(projectId, item.path)} title={`Open ${item.path}/ in Files`} className="text-foreground underline decoration-border underline-offset-2 hover:text-primary hover:decoration-primary">{item.path}/</button></span>) : <span className="text-foreground">no folder yet</span>} · <button type="button" aria-expanded={open} onClick={() => setOpen(!open)} className="text-primary hover:underline">{open ? 'done' : 'change'}</button></p>
    {open && <SharesCard view={view} target={target} projectId={projectId} />}
  </div>
}

/** What the team shares: chosen folders only.
 * Only the owner stops sharing a folder (never the last one); anyone in the Team adds one with "+ Share this folder"
 * (can_add_folder), picked from the Crew's folders the server lists where the Crew is. While a Mac Crew's Mac is off
 * the server says so, and the folder is named instead (the server makes it when the Mac is back). */
function SharesCard({ view, target, projectId }: { view: TeamTabView; target: TeamTarget; projectId: string }) {
  const { team } = view
  const { pending, error, setError, run } = useSave()
  const [picking, setPicking] = useState(false)
  const [parent, setParent] = useState('')
  const [listing, setListing] = useState<TeamFolderListing>()
  const [name, setName] = useState('')
  useEffect(() => {
    if (!picking) return
    let active = true
    setListing(undefined)
    void teamFolders(target, `path=${encodeURIComponent(parent)}`).then(data => { if (active) setListing(data) }).catch(e => { if (active) setError(teamError(e)) })
    return () => { active = false }
  }, [picking, parent, target.project, target.connection]) // eslint-disable-line react-hooks/exhaustive-deps
  const entries = team.folder.folders || []
  const folders = entries.map(entry => entry.path)
  const save = (key: string, next: Team) => run(key, () => saveTeam(target, next))
  const add = async (folder: string) => {
    const clean = folder.trim().replace(/^\/+|\/+$/g, '')
    if (!clean || folders.includes(clean)) return
    if (await save('add', { ...team, folder: { ...team.folder, folders: [...entries, { id: '', path: clean }] } })) { setPicking(false); setName('') }
  }
  return <section aria-label="What the team shares" className={card}>
    <div className="flex items-center gap-2">
      <h3 className="flex-1 font-semibold">What the team shares</h3>
      <AskButton projectId={projectId} card="shares" />
      <span className="text-xs text-muted-foreground">Shared folders</span>
    </div>
    <div className="space-y-1.5">
      {folders.map(folder => <FolderRow key={folder} folder={folder} projectId={projectId} target={target} canRemove={view.can_remove_folder} saving={pending === `remove:${folder}`} disabled={Boolean(pending)}
        onRemove={() => void save(`remove:${folder}`, { ...team, folder: { ...team.folder, folders: entries.filter(f => f.path !== folder) } })} />)}
      {!folders.length && <p className="text-xs text-muted-foreground">Add a folder to share with the Team.</p>}
      {view.can_add_folder && <button type="button" disabled={Boolean(pending)} title="Choose a folder of this project to share with the Team"
        onClick={() => { setPicking(!picking); setParent('') }} className="rounded-full border border-dashed border-border px-3 py-1 text-xs hover:bg-muted">+ Share this folder</button>}
    </div>
    {picking && <div className="space-y-2 rounded-lg bg-muted/40 p-3 text-xs">
      {listing?.offline ? <>
        <p>{listing.offline}</p>
        <form className="flex items-center gap-2" onSubmit={e => { e.preventDefault(); void add(name) }}>
          <input aria-label="Folder name" placeholder="Folder name" value={name} onChange={e => setName(e.target.value)} className="min-w-0 flex-1 rounded-md border border-border bg-background px-2 py-1 text-xs" />
          <Button size="sm" type="submit" disabled={Boolean(pending) || !name.trim()}><Saving on={pending === 'add'}>{null}</Saving>Share this folder</Button>
        </form>
      </> : <>
        <div className="flex items-center gap-2"><button type="button" onClick={() => setParent(parent.split('/').slice(0, -1).join('/'))} className="text-primary">{parent ? '← Up' : 'Project'}</button><span>{parent}</span></div>
        {!listing && <Loader2 aria-label="Loading folders" className="h-3.5 w-3.5 animate-spin text-muted-foreground" />}
        {listing?.folders.map(folder => <button key={folder} type="button" onClick={() => setParent(folder)} className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left hover:bg-muted"><Folder className="h-3.5 w-3.5" />{folder.split('/').pop()}<ChevronRight className="ml-auto h-3 w-3" /></button>)}
        {parent && listing?.path === parent && <>
          <p>{sizeLine(listing)}</p>
          <Button size="sm" disabled={Boolean(pending) || folders.includes(parent)} onClick={() => void add(parent)}><Saving on={pending === 'add'}>{null}</Saving>Share this folder</Button>
        </>}
      </>}
    </div>}
    {team.folder_note && <p className="text-xs text-muted-foreground">{team.folder_note}</p>}
    <p className="text-xs text-muted-foreground">Not shared: your chats and memory, app files, passwords and keys.</p>
    {error && <p role="alert" className="text-xs text-destructive">{error}</p>}
  </section>
}

/** What an agent uses, as the server lists it (the person's own sign-ins marked yours, sent only to them), and the
 * server's line for what it does when someone else asks. Limits are set up in the agent's own chat (#4715). */
export function AgentDetails({ agent }: { agent: TeamTabAgent }) {
  const uses = agent.uses || []
  return <div className="mb-1 mt-2 rounded-lg border border-border bg-muted/30 px-3 py-2.5 text-[13px]">
    <p className="text-xs text-muted-foreground">Uses</p>
    <div className="mt-1 flex flex-wrap gap-1.5">
      {uses.map(use => <span key={`${use.kind}:${use.name}`} className="rounded-full border border-border px-2 py-px text-xs">{use.name}{use.personal ? ' · yours' : ''}</span>)}
      {agent.uses_note && <span className="text-xs text-muted-foreground">{agent.uses_note}</span>}
      {!uses.length && !agent.uses_note && <span className="text-xs text-muted-foreground">No apps or secrets.</span>}
    </div>
    <p className="mb-1 mt-2.5 text-xs text-muted-foreground">{agent.can_edit_rule ? 'When someone else asks' : 'When you ask it'}</p>
    <p className="rounded-md bg-muted/60 px-2.5 py-2 text-[12.5px] text-muted-foreground">{agent.when_others_line}</p>
  </div>
}

/** The one Leave control, a full-width button at the end of the Team page (shown when the server says the viewer may
 * leave). It opens the server's box of what happens and what stays; Leave in the box sends the request. */
export function LeaveTeam({ target, confirm }: { target: TeamTarget; confirm: TeamConfirm }) {
  const { pending, error, run } = useSave()
  const [asking, setAsking] = useState(false)
  const leave = () => run('leave', async () => {
    await teamRequest({ project: target.project, connection: target.connection }, '/leave', 'POST', {})
    openAppPage('/projects')
  })
  return <div className="space-y-1">
    <Button variant="outline" className="w-full py-3 text-[15px] font-semibold" onClick={() => setAsking(true)}>Leave this Team…</Button>
    {asking && <TeamConfirmDialog confirm={confirm} saving={pending === 'leave'} error={error} onCancel={() => setAsking(false)} onConfirm={() => void leave()} />}
  </div>
}

/** The owner's Stop control (owner, 8 Dec), in place of the old on/off switch: a full-width button at the end of the
 * Team page that opens the server's box first. The people list is kept, so Start Team brings them back. */
function StopTeam({ view, target, confirm }: { view: TeamTabView; target: TeamTarget; confirm: TeamConfirm }) {
  const { pending, error, run } = useSave()
  const [asking, setAsking] = useState(false)
  const stop = () => run('stop', async () => {
    // The owner's own Mac app switches through its Mac, which applies the record at once.
    await switchTeam(target, false, Boolean(view.can_switch && target.localProject))
    setAsking(false)
  })
  return <div className="space-y-1">
    <Button variant="outline" className="w-full py-3 text-[15px] font-semibold" onClick={() => setAsking(true)}>Stop this Team…</Button>
    {asking && <TeamConfirmDialog confirm={confirm} saving={pending === 'stop'} error={error} onCancel={() => setAsking(false)} onConfirm={() => void stop()} />}
  </div>
}
