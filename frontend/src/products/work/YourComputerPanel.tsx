import { forwardRef, useEffect, useState, type ReactNode } from 'react'
import { PROJECT_PAGE_BODY, ProjectBackButton, ProjectPageHeader, TopBarClaim, TopBarHeader } from '../../components/workspace/ProjectPageHeader'
import { ProjectTasksPage } from './ProjectTasksPage'
import { ShareDashboardButton } from '../../components/workflow/ShareDashboardButton'
import { CheckCircle2, ChevronDown, CircleDashed, Cloud, Folder, Laptop, Lock, Terminal, TriangleAlert, Users, type LucideIcon, type LucideProps } from 'lucide-react'
import api from '../../services/api'
import { desktopMachineRequest, type DesktopConnection } from '../../services/desktopConnections'
import { useChatStore } from '../../stores/useChatStore'
import { hasDesktopConnections, useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { laptopSettingsEndpoint } from '../../components/workspace/laptopAccess'
import { Button } from '../../components/ui/Button'
import { CodeLocalFilesSettings } from './CodeFilesPanel'
import { Switch } from '../../components/ui/Switch'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'
import { useLocalFileDevices } from './codeLocalFiles'
import { ConnectServerForm } from '../../components/providers/ProvidersOverview'
import { MachineServerPicker } from './MachineServerPicker'
import { AskButton, teamCard } from './TeamTab'
import { ShareCrew } from './ShareCrew'
import { CrewDashboardsTab } from './CrewDashboardsTab'
import { RemoteControlPhoneQr } from './RemoteControlPhoneQr'
import { DirectRemoteControlCard } from './DirectRemoteControlCard'
export { openCrewAccess, openCrewAskThread } from './MacSharedAgents'
import { teamChanged, useTeamTab } from './teamApi'
import { hasPendingCrewAccess, pendingCrewAccessSection, crewAccessDestination, type CrewAccessSection } from './MacSharedAgents'
import type { CrewAccessLine, CrewAsk, CrewCloudState } from '../../generated/crew-panel'
import { desktopLabels } from '../../utils/desktopPlatform'
import { remoteProjectConnection } from '../../utils/remoteSessions'

type Binding = { connection_id?: string; peer_server?: string; peer_project_id: string; updated_at?: string; editing: 'local' | 'server'; pending_action?: 'update' }
// What of this Crew the server keeps (owner, 4 Nov "Where your data is"): the server lists it by name, e.g. an agent's
// always-online copy or a team's shared folder; empty while everything stays on this Mac.
/** The Access page's shape, written by the server (crew_access_page.go): which tabs, whether this app holds the Mac's
 * controls ("mac") or shows the Mac-only rows as text, those rows' text, and the extra sections. */
type AccessTab = { id: CrewAccessSection; label: string; detail?: string; group?: 'team' | 'online' }
// The Mac online tab's This Mac card, worded by the server (crew_access_page.go crewAccessMacCard).
type MacCard = { online: boolean; status: string; line: string; kept?: string; reach?: { who: string; how: string }[]; machine_kind?: string; machine_name?: string }
type SyncStatus = { place?: CloudState; role?: string; machine_kind?: string; machine_name?: string; message?: string; binding: Binding | null; shared_agents?: number
  access_view?: string; access_summary?: string; access_here?: 'mac'; access_tabs?: AccessTab[]; access_mac?: MacCard; access_mac_locked?: string; access_laptop?: boolean; access_co_owners?: boolean
 }
type LaptopSettings = { device_id: string; folders: { id: string; path: string; access: 'read' | 'write' }[]; commands: boolean }

/** In the AgentWorks app a Crew lives on this Mac or online (owner, 3 Nov); on a server the page is its laptop access. */
export const crewCloudMode = () => hasDesktopConnections()

export type CloudState = CrewCloudState
export type { CrewAccessLine, CrewAsk }
import { captureChatIdentity, getAccountScopedStorageKey, isChatIdentityCurrent, onChatIdentityInvalidate, readPersistedChatOwner } from '../../utils/chatIdentity'

type PlaceEntry = { place?: CloudState; chatOnly?: boolean; chatOnlyLine?: string; projectUser?: boolean; shared?: number; asking?: CrewAsk[]; listeners: Set<(place?: CloudState) => void>; timer?: number; abort?: AbortController; load?: () => void; refused?: boolean }
const placeCache = new Map<string, PlaceEntry>()
const refusedSyncProjects = new Set<string>()

function placeCacheKey(projectId: string, identity = captureChatIdentity()): string {
  return `${identity}:${projectId}`
}

onChatIdentityInvalidate(() => {
  for (const entry of placeCache.values()) {
    if (entry.timer !== undefined) window.clearInterval(entry.timer)
    entry.abort?.abort()
  }
  placeCache.clear()
  refusedSyncProjects.clear()
})

if (typeof window !== 'undefined') {
  window.addEventListener('agentworks:team-updated', event => {
    const detail = (event as CustomEvent<{ own?: boolean; project?: string } | undefined>).detail
    if (!detail?.own) return
    if (detail.project) refusedSyncProjects.delete(placeCacheKey(detail.project))
    else refusedSyncProjects.clear()
  })
}

function isSyncRefusalError(cause: unknown): boolean {
  const status = (cause as { response?: { status?: number }; status?: number } | null | undefined)?.response?.status
    ?? (cause as { status?: number } | null | undefined)?.status
  return status === 401 || status === 403 || status === 404
}

function watchCrewPlace(projectId: string, listener: (place?: CloudState) => void) {
  const identity = captureChatIdentity()
  const key = placeCacheKey(projectId, identity)
  let entry = placeCache.get(key)
  if (!entry) {
    const created: PlaceEntry = { listeners: new Set(), refused: refusedSyncProjects.has(key) }
    entry = created
    placeCache.set(key, created)
    const load = () => {
      if (!isChatIdentityCurrent(identity) || created.refused) return
      created.abort?.abort()
      created.abort = new AbortController()
      void api.get<{ place?: CloudState; chat_only?: boolean; chat_only_line?: string; project_user?: boolean; shared_agents?: number; asking?: CrewAsk[] }>(`/api/crew-sync/${encodeURIComponent(projectId)}`, { signal: created.abort.signal, skipSessionContext: true })
        .then(({ data }) => {
          if (!isChatIdentityCurrent(identity)) return
          refusedSyncProjects.delete(key)
          const shared = data.shared_agents || 0
          const asking = data.asking || []
          const chatOnly = data.chat_only === true
          const chatOnlyLine = typeof data.chat_only_line === 'string' && data.chat_only_line ? data.chat_only_line : undefined
          const projectUser = data.project_user === true
          if (!data.place || (data.place === created.place && chatOnly === Boolean(created.chatOnly) && chatOnlyLine === created.chatOnlyLine && projectUser === Boolean(created.projectUser) && shared === created.shared && JSON.stringify(asking) === JSON.stringify(created.asking || []))) return
          created.place = data.place
          created.chatOnly = chatOnly
          created.chatOnlyLine = chatOnlyLine
          created.projectUser = projectUser
          created.shared = shared
          created.asking = asking
          created.listeners.forEach(notify => notify(data.place))
        }).catch((cause) => {
          // #4651, #6687: stop polling after an explicit access/not-found refusal and remember
          // refusal across remounts until identity changes or an explicit refresh.
          if (isSyncRefusalError(cause)) {
            created.refused = true
            if (isChatIdentityCurrent(identity)) refusedSyncProjects.add(key)
            if (created.timer !== undefined) {
              window.clearInterval(created.timer)
              created.timer = undefined
            }
          }
        })
    }
    created.load = load
    if (!created.refused) {
      load()
      if (!created.refused) {
        created.timer = window.setInterval(() => { if (!document.hidden) load() }, 5000)
      }
    }
  }
  entry.listeners.add(listener)
  listener(entry.place)
  const watched = entry
  return () => {
    watched.listeners.delete(listener)
    if (watched.listeners.size > 0) return
    if (watched.timer !== undefined) window.clearInterval(watched.timer)
    watched.abort?.abort()
    if (placeCache.get(key) === watched) placeCache.delete(key)
  }
}

/** Reads a Crew's place again at once, after an action changed it (Reach on/off), so every panel agrees. */
export function refreshCrewPlace(projectId: string) {
  const key = placeCacheKey(projectId)
  refusedSyncProjects.delete(key)
  const entry = placeCache.get(key)
  if (entry) {
    entry.refused = false
    entry.load?.()
  }
}

/** Where the Crew lives, as the server reports it (crew-sync status "place"); the page only shows it. */
export function useYourComputerSummary(enabled: boolean, projectId?: string): CloudState | undefined {
  const [state, setState] = useState<CloudState>()
  useEffect(() => {
    setState(undefined)
    if (!enabled || !projectId) return
    return watchCrewPlace(projectId, setState)
  }, [enabled, projectId])
  return state
}

/** The server's one line above the chat of your own Mac copy opened through the server (owner, 12 Nov). */
export function useCrewChatOnlyLine(projectId?: string): string | undefined {
  const [line, setLine] = useState<string>()
  useEffect(() => {
    setLine(undefined)
    if (!projectId) return
    return watchCrewPlace(projectId, () => setLine(placeCache.get(placeCacheKey(projectId))?.chatOnlyLine))
  }, [projectId])
  return line
}

/** The server's flag: this person reaches their own Mac Crew through the server, so the screen is its chat alone. */
export function useCrewChatOnly(projectId?: string): boolean {
  const [chatOnly, setChatOnly] = useState(false)
  useEffect(() => {
    setChatOnly(false)
    if (!projectId) return
    return watchCrewPlace(projectId, () => setChatOnly(placeCache.get(placeCacheKey(projectId))?.chatOnly === true))
  }, [projectId])
  return chatOnly
}

/** The server's flag: this person is a User of this server project (crew_setup_lock.go), so the screen is their chat
 * and the project's dashboard, nothing else. */
export function useCrewProjectUser(projectId?: string): boolean {
  const [projectUser, setProjectUser] = useState(false)
  useEffect(() => {
    setProjectUser(false)
    if (!projectId) return
    return watchCrewPlace(projectId, () => setProjectUser(placeCache.get(placeCacheKey(projectId))?.projectUser === true))
  }, [projectId])
  return projectUser
}

/** Who asked this Crew's shared agents on this Mac lately, newest first (owner, 3 Nov). */
export function useCrewAsking(projectId?: string): CrewAsk[] {
  const [asking, setAsking] = useState<CrewAsk[]>([])
  useEffect(() => {
    setAsking([])
    if (!projectId) return
    return watchCrewPlace(projectId, () => setAsking(placeCache.get(placeCacheKey(projectId))?.asking || []))
  }, [projectId])
  return asking
}

/** The page's one flag: this Crew lives on its owner's Mac and this screen is not that Mac (the website or phone),
 * so its online record is empty. Every panel decides from this, never from its own data. */
export function useCrewLivesOnMac(projectId?: string): boolean {
  const place = useYourComputerSummary(Boolean(projectId), projectId)
  // The Mac app's own local Crews are the Mac itself; the same Crew opened through a connected server is its online copy.
  return (place === 'mac' || place === 'mac_off') && !(crewCloudMode() && getRawActiveWorkspaceId() === 'local')
}

/** The Access row icon: a terminal for a Linux machine, a laptop for a Mac, a cloud online, people for someone else's Crew, with a dot:
 * green reachable now, grey machine off. */
export function cloudStateIcon(state?: CloudState, theirs = false, machineKind?: string): LucideIcon {
  const Icon = theirs ? Users : state === 'online' ? Cloud : machineKind === 'linux' ? Terminal : Laptop
  const dot = !state || state === 'offline' ? '' : state === 'mac_off' ? 'bg-muted-foreground' : 'bg-emerald-500'
  const key = `${theirs}:${state}:${machineKind || ''}`
  let Marked = tintedIcons.get(key)
  if (!Marked) {
    Marked = forwardRef<SVGSVGElement, LucideProps>(({ className, ...props }, ref) => <span className="relative inline-flex shrink-0"><Icon ref={ref} {...props} className={className} />{dot && <span aria-hidden="true" className={`absolute -bottom-0.5 -right-0.5 h-1.5 w-1.5 rounded-full ring-1 ring-background ${dot}`} />}</span>) as unknown as LucideIcon
    Marked.displayName = 'AccessIcon'
    tintedIcons.set(key, Marked)
  }
  return Marked
}
const tintedIcons = new Map<string, LucideIcon>()

/** Remote Control ('mac'), Tasks and Artifacts stay in the compact right side pane alongside chat (owner, 6 and 8 Dec:
 * only the Team view takes the full screen; live dashboards and motion open full width from the left menu). */
export function accessSectionUsesFullWidth(section: CrewAccessSection, shown?: CrewAccessSection): boolean {
  // Autopilot opened wide uses the whole screen (owner, 8 Dec); a task's page stays in the side pane.
  if (section === 'autopilot') return true
  if (section === 'tasks' || section === 'artifacts' || section === 'dashboards') return false
  return section !== 'mac' && shown !== 'mac'
}

/** The one Access page (owner, 5 Nov: "one Access page, not two"), the same in the Mac app and on the website. The
 * server's crew-sync reply decides it: the tabs, and whether this app holds the Mac's controls (the Mac app's own Crew)
 * or shows those rows as text (the website, or a Crew from a server); then the People and Dashboards tabs and laptop
 * access where the server lists them. */
export function YourComputerPanel({ projectId, sessionId, workspacePath, onFullScreen, onBack }: { projectId: string; sessionId?: string; workspacePath?: string; canEdit?: boolean; onFullScreen?: (full: boolean) => void; onBack?: () => void }) {
  return <div><CrewAccessPage projectId={projectId} sessionId={sessionId} workspacePath={workspacePath} onFullScreen={onFullScreen} onBack={onBack} /></div>
}

function CrewAccessPage({ projectId, sessionId, workspacePath, onFullScreen, onBack }: { projectId: string; sessionId?: string; workspacePath?: string; onFullScreen?: (full: boolean) => void; onBack?: () => void }) {
  const team = useTeamTab(projectId).view?.team
    // The last Online tab is remembered per Crew in this browser (owner, 5 Nov); Team is its own page, opened from its
  // menu row or by an agent asking for its sharing, so it is never the remembered tab.
  const legacyTabKey = `agentworks:crew-access-tab:${projectId}`
  const tabKey = getAccountScopedStorageKey(legacyTabKey)
  const readSavedSection = (): CrewAccessSection => {
    if (hasPendingCrewAccess(projectId)) return pendingCrewAccessSection(projectId)
    try {
      const saved = window.localStorage.getItem(tabKey)
        ?? (readPersistedChatOwner() === null ? window.localStorage.getItem(legacyTabKey) : null)
      if (saved === 'mac' || saved === 'dashboards' || saved === 'artifacts') return crewAccessDestination(saved)
    } catch { /* storage unavailable */ }
    return 'mac'
  }
  const [section, setSectionState] = useState<CrewAccessSection>(readSavedSection)
  useEffect(() => {
    setSectionState(readSavedSection())
  }, [projectId, tabKey]) // eslint-disable-line react-hooks/exhaustive-deps
  const setSection = (next: CrewAccessSection) => { next = crewAccessDestination(next); setSectionState(next); if (next !== 'team' && next !== 'artifacts' && next !== 'tasks' && next !== 'autopilot') try { window.localStorage.setItem(tabKey, next) } catch { /* storage unavailable */ } }
  useEffect(() => {
    const openTeam = (event: Event) => { const detail = (event as CustomEvent<{ projectId: string; section?: CrewAccessSection }>).detail; if (detail?.projectId === projectId) setSection(detail.section || 'team') }
    window.addEventListener('agentworks:open-crew-access', openTeam)
    return () => window.removeEventListener('agentworks:open-crew-access', openTeam)
  }, [projectId])
  const allConnections = useConnectedWorkStore(state => state.connections)
  const remoteConnId = remoteProjectConnection(projectId)
  const sshMachine = remoteConnId ? allConnections.find(item => item.id === remoteConnId && item.kind === 'ssh') : undefined
  const activeWorkspaceId = getRawActiveWorkspaceId()
  const remoteServerConnection = remoteConnId
    ? allConnections.find(item => item.id === remoteConnId && item.kind !== 'ssh')
    : (activeWorkspaceId && activeWorkspaceId !== 'local'
        ? allConnections.find(item => item.id === activeWorkspaceId && item.kind !== 'ssh')
        : undefined)
  const macServerConnections = allConnections.filter(item => item.id !== 'local' && item.kind !== 'ssh')
  const [sshServerConnections, setSSHServerConnections] = useState<DesktopConnection[]>([])
  const [sshConnectionsLoaded, setSSHConnectionsLoaded] = useState(!sshMachine)
  const [status, setStatus] = useState<SyncStatus | null>(null)
  const [busy, setBusy] = useState(false)
  const [reaching, setReaching] = useState(false)
  const [error, setError] = useState('')
  const [reload, setReload] = useState(0)
  useEffect(() => {
    if (!sshMachine) {
      setSSHServerConnections([])
      setSSHConnectionsLoaded(true)
      return
    }
    let active = true
    setSSHConnectionsLoaded(false)
    void desktopMachineRequest<{ connections?: DesktopConnection[] }>(sshMachine.id, '')
      .then(data => {
        if (!active) return
        setSSHServerConnections((data.connections || []).filter(item => item.id !== 'local' && item.kind !== 'ssh'))
        setSSHConnectionsLoaded(true)
      })
      .catch(() => {
        if (!active) return
        setSSHServerConnections([])
        setSSHConnectionsLoaded(true)
      })
    return () => { active = false }
  }, [sshMachine?.id, reload]) // eslint-disable-line react-hooks/exhaustive-deps
  const connections = sshMachine ? sshServerConnections : macServerConnections
  // Show the phone sign-in QR directly when Remote Control is on (#5764); Hide QR unmounts and revokes the code.
  const [open, setOpen] = useState<'' | 'code'>('code')
  useEffect(() => {
    setStatus(null)
    const abort = new AbortController()
    const identity = captureChatIdentity()
    const key = placeCacheKey(projectId, identity)
    let timer: number | undefined
    let stopped = refusedSyncProjects.has(key)
    const stopPolling = () => {
      stopped = true
      if (timer !== undefined) {
        window.clearInterval(timer)
        timer = undefined
      }
    }
    const load = () => {
      if (!isChatIdentityCurrent(identity) || stopped) return
      void api.get<SyncStatus>(`/api/crew-sync/${encodeURIComponent(projectId)}`, { signal: abort.signal, skipSessionContext: true })
        .then(({ data }) => {
          if (!abort.signal.aborted && isChatIdentityCurrent(identity)) {
            refusedSyncProjects.delete(key)
            setStatus(data)
          }
        })
        .catch((cause) => {
          if (isSyncRefusalError(cause)) {
            if (isChatIdentityCurrent(identity)) refusedSyncProjects.add(key)
            stopPolling()
          }
        })
    }
    const onTeamUpdated = (event: Event) => {
      const detail = (event as CustomEvent<{ own?: boolean; project?: string } | undefined>).detail
      if (stopped) {
        if (!detail?.own) return
        if (detail.project && detail.project !== projectId) return
        refusedSyncProjects.delete(key)
        stopped = false
      }
      load()
    }
    if (!stopped) {
      load()
      if (!stopped) {
        timer = window.setInterval(() => { if (!document.hidden) load() }, 5000)
      }
    }
    window.addEventListener('agentworks:team-updated', onTeamUpdated)
    return () => { stopPolling(); window.removeEventListener('agentworks:team-updated', onTeamUpdated); abort.abort() }
  }, [projectId, reload])
  // This app holds the Mac's controls only when the server says so (its own local backend); elsewhere they are text.
  const here = status?.access_here === 'mac'
  const binding = status?.binding
  const online = binding?.editing === 'server'
  const target = binding?.connection_id || (connections.length === 1 ? connections[0].id : '')
  // A network is named by its server's address, such as agents.example.com.
  const networkName = (id?: string) => { const item = connections.find(c => c.id === id); try { return item ? new URL(item.server).host : '' } catch { return item?.name || '' } }
  const reach = (via: string) => { setReaching(true); void run('relay', via).finally(() => setReaching(false)) }
  const link = binding?.peer_server ? `${binding.peer_server}/projects/${encodeURIComponent(binding.peer_project_id)}` : ''
  const run = async (action: 'relay' | 'offline', via = target) => {
    setBusy(true); setError('')
    try {
      await desktopMachineRequest<{ message?: string }>(sshMachine?.id, `/${encodeURIComponent(via)}/crew-sync/${encodeURIComponent(projectId)}`, 'POST', { action })
      teamChanged(projectId)
      return true
    }
    catch (cause) { setError(cause instanceof Error ? cause.message : 'It did not finish. Your work is kept.'); return false }
    finally { setBusy(false); setReload(value => value + 1); refreshCrewPlace(projectId) }
  }
  const way = (title: string, line: string, action: ReactNode) => <div className="flex flex-wrap items-center gap-x-2.5 gap-y-2 py-2.5 text-sm">
    <div className="min-w-0 flex-1"><p className="font-semibold">{title}</p><p className="text-[12.5px] text-muted-foreground">{line}</p></div>
    <div className="flex flex-wrap items-center gap-1.5">{action}</div>
  </div>
  // Website and phone: the Mac app opens its Crew on the paired server; an online project opened inside the Mac app
  // uses its connected server URL and connection proxy; the website uses its own origin.
  const remoteServerBase = remoteServerConnection?.server ? remoteServerConnection.server.replace(/\/+$/, '') : ''
  const reachLink = here
    ? link
    : remoteServerBase
      ? `${remoteServerBase}/projects/${encodeURIComponent(projectId)}`
      : `${window.location.origin}/projects/${encodeURIComponent(projectId)}`
  const phoneQrConnectionId = remoteServerConnection?.id
  let onlineHost = ''
  try { onlineHost = reachLink ? new URL(reachLink).host : '' } catch { /* Invalid URL has no display host. */ }
  // Esc goes back too, unless the person is typing or a dialog is open.
  useEffect(() => {
    if (!onBack) return
    const key = (event: KeyboardEvent) => {
      const target = event.target as HTMLElement | null
      if (event.key !== 'Escape' || event.defaultPrevented || target?.closest('input,textarea,select,[contenteditable="true"],[role="dialog"]')) return
      onBack()
    }
    document.addEventListener('keydown', key)
    return () => document.removeEventListener('keydown', key)
  }, [onBack])
  const network = networkName(target) || 'your server'
  const pairedConnection = connections.find(item => item.id === binding?.connection_id)
  const pairedServer = binding?.peer_server || pairedConnection?.server
  let pairedHost = ''
  try { pairedHost = pairedServer ? new URL(pairedServer).host : '' } catch { /* Invalid saved address has no display host. */ }
  const pairedName = pairedConnection?.name || pairedHost

  // Two pages from one reply (owner, 11 Nov: Share split into Team and Online): the server puts each tab in a group; the
  // Team page shows the team tab, the Online page the rest. A tab the server does not list for this person falls back
  // to its page's first one.
  const page = section === 'team' ? 'team' : 'online'
  const allTabs = (status?.access_tabs || []).filter(item => item.id !== 'dashboards' && item.id !== 'artifacts')
  const pageTabs = allTabs.filter(item => (item.group || 'online') === page)
  const tabs = pageTabs.length ? pageTabs : allTabs
  const shown: CrewAccessSection | undefined = tabs.some(item => item.id === section) ? section : tabs[0]?.id
  const fullWidth = accessSectionUsesFullWidth(section, shown)
  useEffect(() => {
    onFullScreen?.(fullWidth)
    return () => onFullScreen?.(false)
  }, [fullWidth, onFullScreen])
  const needsServer = here && (!sshMachine || sshConnectionsLoaded) && !connections.length && !online
  // Old tab links and saved choices resolve to this standalone page, not Online.
  // Tasks open in the side pane next to the chat (owner, 6 Dec); only the Team page takes the full screen.
  if (section === 'tasks' || section === 'autopilot') return <ProjectTasksPage wide={section === 'autopilot'} projectId={projectId} workspacePath={workspacePath} onBack={onBack}/>
  // Deploys: the Team's way of shipping, opened from the project menu (owner, 8 Dec; was Team › Release process).
  if (section === 'artifacts') return <section aria-label="Artifacts page" className="text-sm">
    {/* A server project's dashboard Share: Team, Specific people, Whole company or Anyone with the link (#6416). */}
    <ProjectPageHeader title="Artifacts" onBack={onBack} actions={status?.access_co_owners && workspacePath ? <ShareDashboardButton workspacePath={workspacePath} label="Share dashboard" /> : undefined}/>
    <div className={PROJECT_PAGE_BODY}>
      <CrewDashboardsTab projectId={projectId} />
    </div>
  </section>
  if (!status) return <p role="status" className="p-4 text-sm text-muted-foreground">Loading…</p>
  if (status.access_view === 'summary') return <p className="p-4 text-sm text-muted-foreground">{status.access_summary}</p>
  // A row only the Mac can change, as the server words it here.
  const serverCopies = [...(team?.server_data ? [{ name: `Shared with the team: ${team.server_data.name}`, detail: 'kept on the server so your team can sync it' }] : [])]
  // Flush when the Team page renders its own pinned top tab bar so sticky top-0 sits at y=0 without negative margins (#5570).
  const flushTeamPage = !(here && needsServer) && shown === 'team' && tabs.length <= 1 && !(status.access_co_owners && workspacePath)
  const showHeader = tabs.length > 1 || shown !== 'team' || Boolean(status.access_co_owners && workspacePath)
  const headerTitle = tabs[0]?.label || (shown === 'team' ? 'Team' : 'Remote Control')
  // Team on while Mac online is off (the Mac app's own Crew): the Mac turns both on (the server decides, owner 5 Nov).
  return <div className="text-sm">
    {/* Unified borderless h-10 right-panel header (#5602): ← on left + flat underline tabs or plain title. */}
    {showHeader && <TopBarHeader>
      {onBack && <ProjectBackButton onClick={onBack}/>}
      {tabs.length > 1 ? <div role="tablist" aria-label={page === 'team' ? 'Team' : 'Online'} className="flex min-w-0 flex-1 items-center gap-0.5 overflow-x-auto">
        {tabs.map((item, index) => <button key={item.id} type="button" role="tab" id={`crew-access-${projectId}-${item.id}`} aria-controls={`crew-access-panel-${projectId}-${item.id}`} aria-selected={shown === item.id} tabIndex={shown === item.id ? 0 : -1} title={item.detail}
          onClick={() => setSection(item.id)} onKeyDown={event => {
            const next = event.key === 'ArrowRight' ? (index + 1) % tabs.length : event.key === 'ArrowLeft' ? (index + tabs.length - 1) % tabs.length : event.key === 'Home' ? 0 : event.key === 'End' ? tabs.length - 1 : -1
            if (next < 0) return
            event.preventDefault(); setSection(tabs[next].id); document.getElementById(`crew-access-${projectId}-${tabs[next].id}`)?.focus()
          }} className={`relative shrink-0 px-2.5 py-2.5 text-xs font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring ${shown === item.id ? 'text-foreground after:absolute after:inset-x-2 after:bottom-0 after:h-0.5 after:rounded-full after:bg-foreground' : 'text-muted-foreground hover:text-foreground'}`}>
          <span className="whitespace-nowrap">{item.label}</span>
        </button>)}
      </div> : <h2 className="min-w-0 flex-1 truncate text-sm font-semibold text-foreground">{headerTitle}</h2>}
    </TopBarHeader>}
    {/* The Team page inside keeps its own header local when this one sits in the top bar. */}
    <TopBarClaim claimed={showHeader}>
    <div className={flushTeamPage ? '' : 'space-y-3.5 p-4'}>
    {/* Unified Remote Control card on this computer (#5797 / #5756): works with or without connected servers,
        letting non-Team projects choose between Just this Mac (direct tunnel) and Via server, with collapsed Details. */}
    {here && !online && shown === 'mac' && (
      <section role="tabpanel" id={`crew-access-panel-${projectId}-mac`} aria-labelledby={`crew-access-${projectId}-mac`} className="space-y-3">
        <DirectRemoteControlCard
          key={projectId}
          projectId={projectId}
          directConnectionId={sshMachine?.id}
          machineName={sshMachine?.name}
          connections={connections.map(item => ({ id: item.id, name: item.name, host: networkName(item.id) }))}
          serverBinding={binding ? {
            connectionId: binding.connection_id,
            peerServer: binding.peer_server,
            peerProjectId: binding.peer_project_id,
            host: pairedHost,
            name: pairedName,
          } : null}
          serverOnline={Boolean(status.access_mac?.online)}
          serverLocked={status.access_mac_locked}
          serverStatusText={status.access_mac?.status}
          serverKept={status.access_mac?.kept}
          serverReach={status.access_mac?.reach}
          hasServerCopies={serverCopies.length > 0}
          serverBusy={busy || reaching}
          serverError={error}
          onServerTurnOn={(via) => { reach(via) }}
          onServerTurnOff={() => run('offline')}
          onOpenTeam={() => setSection('team')}
          onServerConnected={() => setReload(value => value + 1)}
        />
      </section>
    )}
    {here && online && shown === 'mac' && (link && binding?.peer_project_id ? (
      <section role="tabpanel" id={`crew-access-panel-${projectId}-mac`} aria-labelledby={`crew-access-${projectId}-mac`} className="space-y-3">
        <section aria-label="Online project" className={teamCard}>
          <div className="flex items-center gap-2.5">
            <span aria-hidden="true" className="h-2 w-2 shrink-0 rounded-full bg-emerald-500 ring-2 ring-emerald-500/20" />
            <span className="min-w-0 flex-1 truncate text-[15px] font-semibold">{onlineHost ? `Online · ${onlineHost}` : 'Online'}</span>
          </div>
          <p className="text-[12.5px] text-muted-foreground">{`This project now runs on ${network}.`}</p>
          <div className="border-t border-border">
            {way('Open on your phone', 'Scan once to sign in and open this project', <>
              <Button className="h-7 rounded-full px-3" size="sm" variant="outline" onClick={() => window.open(link, '_blank', 'noopener,noreferrer')}>Open</Button>
              <Button className="h-7 rounded-full px-3" size="sm" variant="outline" aria-expanded={open === 'code'} aria-controls={`crew-phone-code-${projectId}`} onClick={() => setOpen(open === 'code' ? '' : 'code')}>{open === 'code' ? 'Hide QR' : 'QR for phone'}</Button>
            </>)}
            {open === 'code' && (
              <div id={`crew-phone-code-${projectId}`}>
                <RemoteControlPhoneQr
                  reachLink={link}
                  targetProjectId={binding.peer_project_id}
                  desktopConnectionId={binding.connection_id}
                />
              </div>
            )}
          </div>
        </section>
      </section>
    ) : <MacDataLine>{`This project now runs on ${network}.`}</MacDataLine>)}
    {needsServer && shown !== 'mac' && <SignInToServer
      sshConnectionId={sshMachine?.id}
      machineName={sshMachine?.name}
      onConnected={() => setReload(value => value + 1)}
    />}
    {/* Website / non-Mac view: online server projects get a compact phone QR card (#6906); Mac/Linux relay projects keep their machine card. */}
    {!here && shown === 'mac' && (() => {
      const isServerOnlineProject = !status.access_mac && (status.access_view === 'server_crew' || status.place === 'online' || status.role === 'member')
      if (isServerOnlineProject) {
        return <section role="tabpanel" id={`crew-access-panel-${projectId}-mac`} aria-labelledby={`crew-access-${projectId}-mac`} className="space-y-3">
          <section aria-label="Online project" className={teamCard}>
            <div className="flex items-center gap-2.5">
              <span aria-hidden="true" className="h-2 w-2 shrink-0 rounded-full bg-emerald-500 ring-2 ring-emerald-500/20" />
              <span className="min-w-0 flex-1 truncate text-[15px] font-semibold">{onlineHost ? `Online · ${onlineHost}` : 'Online'}</span>
            </div>
            <p className="text-[12.5px] text-muted-foreground">Always reachable on your phone — no Mac needed.</p>
            {reachLink && (
              <div className="border-t border-border">
                {way('Open on your phone', 'Scan once to sign in and open this project', <>
                  <Button className="h-7 rounded-full px-3" size="sm" variant="outline" onClick={() => window.open(reachLink, '_blank', 'noopener,noreferrer')}>Open</Button>
                  <Button className="h-7 rounded-full px-3" size="sm" variant="outline" aria-expanded={open === 'code'} aria-controls={`crew-phone-code-${projectId}`} onClick={() => setOpen(open === 'code' ? '' : 'code')}>{open === 'code' ? 'Hide QR' : 'QR for phone'}</Button>
                </>)}
                {open === 'code' && (
                  <div id={`crew-phone-code-${projectId}`}>
                    <RemoteControlPhoneQr
                      reachLink={reachLink}
                      targetProjectId={projectId}
                      desktopConnectionId={phoneQrConnectionId}
                    />
                  </div>
                )}
              </div>
            )}
          </section>
        </section>
      }
      const cardIsLinux = status.access_mac?.machine_kind === 'linux' || status.machine_kind === 'linux'
      const cardHeading = cardIsLinux ? (status.access_mac?.machine_name || status.machine_name || 'Linux machine') : desktopLabels().ThisComputer
      return <section role="tabpanel" id={`crew-access-panel-${projectId}-mac`} aria-labelledby={`crew-access-${projectId}-mac`} className="space-y-3">
      <section aria-label={cardHeading} className={teamCard}>
        <div className="flex items-center gap-2">{cardIsLinux && <Terminal aria-hidden="true" className="h-4 w-4 text-muted-foreground" />}<h3 className="flex-1 font-semibold">{cardHeading}</h3><AskButton projectId={projectId} card="mac" /></div>
        <div className="flex items-center gap-2.5">
          <span aria-hidden="true" className={`h-2 w-2 shrink-0 rounded-full ${status.access_mac?.online ? 'bg-emerald-500 ring-2 ring-emerald-500/20' : 'bg-muted-foreground/60'}`} />
          <span className="min-w-0 flex-1 truncate text-[15px] font-semibold">{status.access_mac?.status}</span>
          {status.access_mac_locked
            ? <span className="inline-flex shrink-0 items-center gap-1.5 rounded-full border border-border px-2.5 py-0.5 text-xs text-muted-foreground"><Lock aria-hidden="true" className="h-3 w-3" />{status.access_mac_locked}</span>
            : <span title={cardIsLinux ? `Turn this off on ${cardHeading}.` : 'Turn this off in the Mac app.'}><Switch aria-label="Remote Control" checked disabled /></span>}
        </div>
        {status.access_mac?.line && <p className="text-[12.5px] text-muted-foreground">{status.access_mac.line}</p>}
        {reachLink && (
          <div className="border-t border-border">
            {way('Website and phone', 'Open this project in any browser', <>
              <Button className="h-7 rounded-full px-3" size="sm" variant="outline" onClick={() => window.open(reachLink, '_blank', 'noopener,noreferrer')}>Open</Button>
              <Button className="h-7 rounded-full px-3" size="sm" variant="outline" aria-expanded={open === 'code'} aria-controls={`crew-phone-code-${projectId}`} onClick={() => setOpen(open === 'code' ? '' : 'code')}>{open === 'code' ? 'Hide QR' : 'QR for phone'}</Button>
            </>)}
            {open === 'code' && (
              <div id={`crew-phone-code-${projectId}`}>
                <RemoteControlPhoneQr
                  reachLink={reachLink}
                  targetProjectId={projectId}
                  desktopConnectionId={phoneQrConnectionId}
                />
              </div>
            )}
          </div>
        )}
        {(status.access_mac?.kept || !!status.access_mac?.reach?.length) && (
          <details className="group border-t border-border pt-2">
            <summary className="flex cursor-pointer list-none items-center justify-between text-xs font-medium text-muted-foreground hover:text-foreground [&::-webkit-details-marker]:hidden">
              <span>Details · who can reach this</span>
              <ChevronDown aria-hidden="true" className="h-3.5 w-3.5 transition-transform group-open:rotate-180" />
            </summary>
            <div className="mt-2 space-y-2 text-xs">
              {!!status.access_mac?.reach?.length && (
                <dl className="divide-y divide-border">
                  {status.access_mac.reach.map(row => (
                    <div key={row.who} className="grid grid-cols-[38%_1fr] gap-2 py-1.5">
                      <dt className="font-medium text-foreground">{row.who}</dt>
                      <dd className="text-muted-foreground">{row.how}</dd>
                    </div>
                  ))}
                </dl>
              )}
              {status.access_mac?.kept && (
                <p className="text-[11.5px] text-muted-foreground">
                  {status.access_mac.kept}
                  {serverCopies.length > 0 && <> <button type="button" className="text-primary hover:underline" onClick={() => setSection('team')}>What's kept on the server</button></>}
                </p>
              )}
            </div>
          </details>
        )}
      </section>
    </section>
    })()}
    {/* Team (owner, 11 Nov: its own menu row and page): the server's /share reply's team option. The Mac app's own Crew
        turns the Team on through the Mac while Mac online is off. */}
    {!(here && needsServer) && shown === 'team' && <section role="tabpanel" id={`crew-access-panel-${projectId}-team`} aria-labelledby={`crew-access-${projectId}-team`} className={flushTeamPage ? '' : 'space-y-3'}>
      {/* A Crew on the server has co-owners instead of a Team (owner, 21 Nov): the Access panel with Shared with and Co-owners. */}
      {status.access_co_owners && workspacePath
        ? <ShareDashboardButton workspacePath={workspacePath} variant="panel" coOwnersOnly />
        : <ShareCrew projectId={projectId} onBack={tabs.length > 1 ? undefined : onBack} goOnline={here ? { servers: connections.map(item => ({ id: item.id, name: item.name || networkName(item.id) })), go: via => run('relay', via), signIn: () => { setSection('mac') }, machineName: sshMachine?.name, sshConnectionId: sshMachine?.id, onJoined: () => { void useConnectedWorkStore.getState().refresh(true); setReload(value => value + 1) } } : undefined} />}
    </section>}
    {status.access_laptop && shown !== 'mac' && <div className={flushTeamPage ? 'px-4 pb-4' : undefined}><LaptopCard sessionId={sessionId} /></div>}
    {error && <p role="alert" className={`text-xs text-amber-600 ${flushTeamPage ? 'px-4 pb-4' : ''}`}>{error}</p>}
    </div>
    </TopBarClaim>
  </div>
}

function MacDataLine({ children }: { children: ReactNode }) {
  return <p className="px-1 text-[13px] text-muted-foreground">{children}</p>
}

/** The Access page before this machine has a server: why, then the same connect form as Servers. */
function SignInToServer({
  onConnected,
  line,
  sshConnectionId,
  machineName,
}: {
  onConnected: () => void
  line?: string
  sshConnectionId?: string
  machineName?: string
}) {
  const targetName = machineName || desktopLabels().thisComputer
  const description = line ?? (machineName
    ? `Sign in to your company's AgentWorks server so ${machineName} can work with a team and stay online even when your Mac is off. Your files stay on ${machineName}.`
    : `Sign in to your company's AgentWorks server to use this project from your phone and the web and work with a team. Your files stay on ${targetName}.`)
  return <section aria-label={machineName ? `Connect ${machineName} to a server` : 'Sign in to a server'} className="space-y-3 rounded-xl border border-border p-4">
    <p className="text-[13px] text-muted-foreground">{description}</p>
    {sshConnectionId && machineName
      ? <MachineServerPicker sshConnectionId={sshConnectionId} machineName={machineName} onLinked={onConnected} />
      : <ConnectServerForm onConnected={onConnected} />}
  </section>
}


function LaptopCard({ sessionId }: { sessionId?: string }) {
  const tab = useChatStore(state => Object.values(state.chatTabs).find(item => item.sessionId === sessionId))
  const endpoint = laptopSettingsEndpoint(tab?.metadata?.agentProfileId, tab?.metadata?.agentProfileProjectId)
  const { devices } = useLocalFileDevices(Boolean(endpoint), tab?.metadata?.agentProfileWorkspace)
  const [settings, setSettings] = useState<LaptopSettings | null>(null)
  useEffect(() => {
    let active = true
    const load = () => { if (endpoint) void api.get<LaptopSettings>(endpoint, { skipSessionContext: true }).then(({ data }) => { if (active) setSettings(data) }).catch(() => {}) }
    load()
    window.addEventListener('crew-laptop-settings-changed', load)
    return () => { active = false; window.removeEventListener('crew-laptop-settings-changed', load) }
  }, [endpoint])
  const online = Boolean(settings?.device_id && devices.some(item => item.device_id === settings.device_id))
  const summary = !settings ? 'Checking…' : !settings.device_id ? 'Off' : `Your laptop · ${online ? 'online' : 'offline'}`
  return <Card icon={<Laptop className="h-4 w-4 text-muted-foreground" />} title="Laptop access" status={summary} tone={!settings?.device_id ? 'off' : online ? 'ok' : 'warn'} details={<CodeLocalFilesSettings sessionId={sessionId} />}>
    {settings?.device_id && <ul className="space-y-1 text-xs">
      {settings.folders.length === 0 && <li className="text-muted-foreground">No folders shared</li>}
      {settings.folders.map(folder => <li key={folder.id || folder.path} className="flex items-center gap-2"><Folder className="h-3.5 w-3.5 shrink-0 text-muted-foreground" /><span className="min-w-0 flex-1 break-all">{folder.path}</span><span className="text-muted-foreground">{folder.access === 'write' ? 'Read & write' : 'Read'}</span></li>)}
      <li className="flex items-center gap-2"><Terminal className="h-3.5 w-3.5 shrink-0 text-muted-foreground" /><span className="flex-1">Terminal commands</span><span className={settings.commands ? 'font-medium text-amber-600' : 'text-muted-foreground'}>{settings.commands ? 'On' : 'Off'}</span></li>
    </ul>}
  </Card>
}

function Card({ icon, title, status, tone, children, details }: { icon: ReactNode; title: string; status: string; tone: 'ok' | 'off' | 'warn'; children?: ReactNode; details: ReactNode }) {
  const mark = tone === 'ok' ? <CheckCircle2 className="h-4 w-4 text-emerald-500" /> : tone === 'warn' ? <TriangleAlert className="h-4 w-4 text-amber-500" /> : <CircleDashed className="h-4 w-4 text-muted-foreground" />
  return <section aria-label={title} className="rounded-2xl border border-border">
    <div className="space-y-2 p-4">
      <div className="flex items-center gap-2 text-sm font-semibold">{icon}{title}</div>
      <p role="status" className="flex items-center gap-2 text-sm">{mark}{status}</p>
      {children}
    </div>
    <details className="border-t border-border">
      <summary className="cursor-pointer px-4 py-2 text-xs text-muted-foreground">Change</summary>
      <div className="px-4 pb-4">{details}</div>
    </details>
  </section>
}
