import { useEffect, useState } from 'react'
import { createPortal } from 'react-dom'
import type { OnlineProjectRef } from '../../services/api-types'
import { useChatStore } from '../../stores/useChatStore'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { closeWorkspaceChatTab } from '../../utils/closeWorkspaceChatTab'
import { desktopLabels } from '../../utils/desktopPlatform'
import { TID } from '../../testids'
import { AGENT_START_OPTION_EVENT, type AgentStartOption } from './agentStartOption'
import { remoteProjectConnection } from '../../utils/remoteSessions'
import { ConnectSSHModal } from './ConnectSSHModal'
import { FolderChoice } from './FolderChoice'
import { lastOnlinePlace, listOnlinePlaceChoices, onlineHostServer, startAtOnlinePlace } from './onlinePlaces'
import { PlaceCards, type PlaceCard } from './PlaceCards'
import { createSSHChat, linkSSHMachineFolder, listSSHMachineChoices, sshConnectionUnavailableReason, type SSHMachineChoice } from './sshChatPlaces'
import { createOnlineAgent, createOnlineProjectForMac, forgetOnlineProjects, teamChanged, teamFailure, useTeamTab, type TeamTarget } from './teamApi'
import { LINKED_PROJECTS_CHANGED_EVENT } from './WorkLinkedProjectsPanel'

type AgentPlace = PlaceCard & { machine?: SSHMachineChoice; onlineProject?: string
  /** Choosing it opens a chat of this project itself. */
  own?: boolean
  /** The person must choose its folder first. */
  needsFolder?: boolean }

function machinePlace(machine: SSHMachineChoice, away: string): AgentPlace {
  const connected = useConnectedWorkStore.getState().connections.some(item => item.id === machine.connectionId && item.ssh_state === 'online')
  const reason = (connected ? undefined : sshConnectionUnavailableReason(machine.connectionId)) || (machine.unreachable ? `${machine.machineName} can’t be reached right now.` : undefined)
  return { id: `ssh:${machine.connectionId}`, kind: 'ssh', name: machine.machineName, line: reason || away, unavailable: Boolean(reason), machine, needsFolder: machine.linked.length === 0 }
}

/** Where a new agent of a project on this Mac (or an SSH machine) may run: here, its Team's online projects, the machines it may use. */
function useAgentPlaces(projectId: string) {
  const teamState = useTeamTab(projectId)
  const projectConnId = remoteProjectConnection(projectId)
  const sshConn = useConnectedWorkStore(state =>
    projectConnId ? state.connections.find(item => item.id === projectConnId && item.kind === 'ssh') : undefined,
  )
  const isSSHProject = Boolean(sshConn || teamState.target?.sshConnection)
  // This Mac's own project: paired with its Team (localProject) or the Mac app's project before pairing (unbound).
  // Never treat an SSH machine project as running on this Mac (#7236).
  const onThisMac = !isSSHProject && Boolean(teamState.target?.localProject || teamState.unbound)
  const [machines, setMachines] = useState<SSHMachineChoice[]>([])
  const sshStates = useConnectedWorkStore(state => state.connections.filter(item => item.kind === 'ssh').map(item => `${item.id}:${item.ssh_state || ''}`).join(','))
  const server = useConnectedWorkStore(state => state.connections.find(item => item.id === teamState.target?.connection && item.kind !== 'ssh')?.server)
  useEffect(() => {
    if (!onThisMac) { setMachines([]); return }
    let cancelled = false
    const load = () => { void listSSHMachineChoices(projectId).then(items => { if (!cancelled) setMachines(items) }).catch(() => { if (!cancelled) setMachines([]) }) }
    load()
    const onLinked = (event: Event) => {
      const changed = (event as CustomEvent<{ projectId?: string }>).detail?.projectId
      if (!changed || changed === projectId) load()
    }
    window.addEventListener(LINKED_PROJECTS_CHANGED_EVENT, onLinked)
    return () => { cancelled = true; window.removeEventListener(LINKED_PROJECTS_CHANGED_EVENT, onLinked) }
  }, [projectId, onThisMac, sshStates])
  const labels = desktopLabels()
  const away = `Keeps going with ${labels.yourComputer} closed`
  const online = (teamState.view?.online_projects || []).filter(item => item.can_make_agents && item.project_id)
  const sshOwnId = `ssh:${sshConn?.id || teamState.target?.sshConnection || 'self'}`
  const sshHasOnlineChoice = online.length > 0 || Boolean(teamState.target?.connection)
  const places: AgentPlace[] = isSSHProject
    ? (sshHasOnlineChoice ? [
        { id: sshOwnId, kind: 'ssh', name: sshConn?.name || 'This machine', line: away, own: true },
        ...online.map(item => ({ id: `online:${item.project_id}`, kind: 'online' as const, name: online.length > 1 ? `Online · ${item.name}` : 'Online', line: away, onlineProject: item.project_id })),
        ...(online.length === 0 && teamState.target?.connection ? [{ id: 'online:new', kind: 'online' as const, name: 'Online', line: away }] : []),
      ] : [])
    : !onThisMac ? [] : [
      { id: 'mac', kind: 'mac', name: labels.ThisComputer, line: `While ${labels.yourComputer} is on`, own: true },
      ...online.map(item => ({ id: `online:${item.project_id}`, kind: 'online' as const, name: online.length > 1 ? `Online · ${item.name}` : 'Online', line: away, onlineProject: item.project_id })),
      ...(online.length === 0 && teamState.target?.connection ? [{ id: 'online:new', kind: 'online' as const, name: 'Online', line: away }] : []),
      ...machines.map(machine => machinePlace(machine, away)),
    ]
  return { places, target: teamState.target, server, ownPlaceId: isSSHProject ? sshOwnId : 'mac', readMachines: async () => { const items = await listSSHMachineChoices(projectId); setMachines(items); return items } }
}

/** The same for an online project in the Mac app (#6952): online, this Mac, the person's machines. */
function useOnlineProjectPlaces(projectId: string) {
  const onlinePlaces = useConnectedWorkStore(state => state.onlinePlaces)
  const sshStates = useConnectedWorkStore(state => state.connections.filter(item => item.kind === 'ssh').map(item => `${item.id}:${item.ssh_state || ''}`).join(','))
  // Which server it is on (and whether it is a paired machine relay twin) can arrive with the inventory.
  useConnectedWorkStore(state => state.connections)
  const connection = remoteProjectConnection(projectId)
  useConnectedWorkStore(state => (connection ? state.inventory[connection] : undefined))
  const server = onlineHostServer(projectId)
  const hosted = Boolean(server)
  const [machines, setMachines] = useState<SSHMachineChoice[]>([])
  useEffect(() => {
    if (!hosted) { setMachines([]); return }
    let cancelled = false
    void listOnlinePlaceChoices(projectId).then(items => { if (!cancelled) setMachines(items) }).catch(() => { if (!cancelled) setMachines([]) })
    return () => { cancelled = true }
  }, [projectId, hosted, connection, sshStates, onlinePlaces])
  const labels = desktopLabels()
  const away = `Keeps going with ${labels.yourComputer} closed`
  const places: AgentPlace[] = !hosted ? [] : [
    { id: 'online', kind: 'online', name: 'Online', line: away, own: true },
    { id: 'mac', kind: 'mac', name: labels.ThisComputer, line: `While ${labels.yourComputer} is on`, needsFolder: !lastOnlinePlace(projectId) },
    ...machines.map(machine => machinePlace(machine, away)),
  ]
  return { places, server: server?.server, readMachines: async () => { const items = await listOnlinePlaceChoices(projectId); setMachines(items); return items } }
}

/** Starts an empty chat online or on a machine and returns its conversation key. */
async function startElsewhere(projectId: string, projectName: string, target: TeamTarget | undefined, place: AgentPlace, folder?: string): Promise<string> {
  if (place.machine) {
    const at = (folder ? undefined : place.machine.linked[0]) ?? await linkSSHMachineFolder(projectId, projectName, place.machine, folder!)
    const created = await createSSHChat('work', at)
    console.info('[CREW_PLACE]', { event: 'new_agent_place', project: projectId, place: 'ssh', target_project: at.id, connection: at.connectionId })
    return created.conversation_key
  }
  if (!target) throw new Error('This project is not connected to a server.')
  const online = place.onlineProject ?? (await createOnlineProjectForMac(projectId, `${projectName} online`)).project_id
  if (!online) throw new Error('Could not create the online project.')
  const made = await createOnlineAgent(target, online, 'New chat')
  console.info('[CREW_PLACE]', { event: 'new_agent_place', project: projectId, place: 'online', target_project: online, connection: target.connection || '', created_project: !place.onlineProject })
  if (!made.chat_id) throw new Error('The online agent was made, but its chat could not be opened. Find it in the left menu.')
  forgetOnlineProjects(projectId)
  teamChanged(projectId)
  return `${online}:chat:${made.chat_id}`
}

/** Once the chat that takes an empty chat's place is open: what was typed moves to it and the empty chat goes. */
export function replaceEmptyChat(emptyTabId: string, isReplacement: (tab: { tabId: string; key?: string }) => boolean): void {
  let finished = false
  let stop = () => {}
  const swap = () => {
    if (finished) return
    const state = useChatStore.getState()
    const next = state.activeTabId ? state.chatTabs[state.activeTabId] : undefined
    const empty = state.chatTabs[emptyTabId]
    if (!next || next.tabId === emptyTabId || !isReplacement({ tabId: next.tabId, key: next.metadata?.agentProfileConversationKey })) return
    finished = true
    stop()
    // A message sent meanwhile: that chat is in use, so it stays.
    if (!empty || (empty.sessionId && (state.tabEvents[empty.sessionId]?.length ?? 0) > 0)) return
    const draft = state.getTabConfig(emptyTabId)?.inputText
    if (draft?.trim() && !state.getTabConfig(next.tabId)?.inputText?.trim()) state.setTabConfig(next.tabId, { inputText: draft, autoRun: false })
    void closeWorkspaceChatTab(emptyTabId, next.tabId, { silentIfEmpty: true })
  }
  const timer = window.setTimeout(() => { finished = true; stop() }, 60_000)
  const unsubscribe = useChatStore.subscribe(swap)
  stop = () => { window.clearTimeout(timer); unsubscribe() }
  swap()
}

/**
 * Where a new agent runs, in its empty chat (#6841; owner, 10 Dec: "default to local mac, but then clearly show also we
 * can have it online or a machine"). New agent opens a chat on this Mac at once; another place starts an empty chat
 * there, which takes this one's place. Shown until the first message, for a project on this Mac; in the Mac app also
 * for an online project, whose new chats start online (owner, 10 Dec, #6952).
 */
export function AgentPlaces({ tabId, projectId, projectName, current }: { tabId: string; projectId: string; projectName: string; current?: OnlineProjectRef }) {
  const mac = useAgentPlaces(projectId)
  const hosted = useOnlineProjectPlaces(projectId)
  const onlineHost = hosted.places.length > 0
  const { places, server, readMachines } = onlineHost ? hosted : mac
  const [picked, setPicked] = useState<string>()
  const [busy, setBusy] = useState<string>()
  const [adding, setAdding] = useState(false)
  // Starts where the project lives; the other places show only after Change (owner, 12 Dec, #7277).
  const [changing, setChanging] = useState(false)
  if (places.length === 0) return null
  const here = current?.kind === 'ssh' ? `ssh:${current.connection}` : current?.kind === 'mac' ? 'mac' : !current && !onlineHost ? mac.ownPlaceId : current ? `online:${current.id}` : 'online'
  const chosen = picked ?? here
  const start = async (place: AgentPlace, folder?: string) => {
    if (busy) return
    setPicked(undefined)
    setBusy(place.id)
    try {
      if (place.own) {
        await new Promise<void>(done => window.dispatchEvent(new CustomEvent<AgentStartOption>(AGENT_START_OPTION_EVENT, { detail: { projectId, tabId, option: 'mac', done } })))
        return
      }
      const key = onlineHost ? await startAtOnlinePlace(projectId, projectName, place.machine, folder) : await startElsewhere(projectId, projectName, mac.target, place, folder)
      replaceEmptyChat(tabId, tab => tab.key === key)
      window.dispatchEvent(new CustomEvent('agentworks:open-team-agent', { detail: { projectId, key } }))
    } catch (cause) {
      const reason = teamFailure(cause).message
      console.warn('[CREW_PLACE]', { event: 'new_agent_refused', project: projectId, place: place.id, reason })
      useChatStore.getState().addToast(reason, 'error')
    } finally { setBusy(undefined) }
  }
  const pick = (id: string) => {
    const place = places.find(item => item.id === id)
    if (!place || place.unavailable) return
    if (id === here) { setPicked(undefined); return }
    // Making an online project, or choosing a machine's folder, takes one more click.
    if (id === 'online:new' || place.needsFolder) { setPicked(id); return }
    void start(place)
  }
  const machineAdded = async (machine: { id: string; name: string }) => {
    setAdding(false)
    try {
      await useConnectedWorkStore.getState().refresh(true)
      const machines = await readMachines()
      if (machines.some(item => item.connectionId === machine.id)) setPicked(`ssh:${machine.id}`)
      else useChatStore.getState().addToast(`${machine.name} uses another company’s server, so it can’t run ${projectName} chats.`, 'error')
    } catch (cause) { useChatStore.getState().addToast(teamFailure(cause).message, 'error') }
  }
  const at = places.find(item => item.id === chosen)
  const hasFolder = Boolean(at?.machine || (onlineHost && at?.kind === 'mac'))
  const folder = chosen !== here ? null : current?.folder ?? (at?.kind === 'mac' ? 'new' : null)
  const herePlace = places.find(item => item.id === here)
  if (!changing && !picked && !busy && !adding) return <div className="w-full max-w-xl text-center text-xs text-muted-foreground" data-testid={TID.AGENT_PLACES}>
    Runs on <b className="font-medium text-foreground">{herePlace?.name || current?.name || desktopLabels().ThisComputer}</b> · <button type="button" data-testid={TID.AGENT_PLACES_CHANGE} onClick={() => setChanging(true)} className="rounded text-primary hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">Change</button>
  </div>
  return <div className="w-full max-w-xl" data-testid={TID.AGENT_PLACES}>
    <p className="mb-1.5 flex justify-between text-xs text-muted-foreground">Runs on<button type="button" onClick={() => { setChanging(false); setPicked(undefined) }} className="rounded text-primary hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">Done</button></p>
    <PlaceCards places={places} value={chosen} busy={busy} onPick={pick} />
    <div className="mt-2 flex min-h-7 flex-wrap items-center gap-2 text-xs text-muted-foreground">
      {at && hasFolder && !busy && <><span>Folder on {at.machine ? at.name : desktopLabels().thisComputer}</span>
        <FolderChoice key={at.id} value={folder} onChange={next => { void start(at, next) }} connection={at.machine?.connectionId} machineName={at.machine && at.name} newFolderName={projectName} newFolderLine={`named “${projectName}”`} />
        {onlineHost && <span>Only you see this agent</span>}</>}
      {chosen === 'online:new' && at && !busy && <><span>Makes “{projectName} online” on the server.</span>
        <button type="button" onClick={() => void start(at)} className="rounded-md bg-primary px-2.5 py-1 text-primary-foreground hover:opacity-90 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">Start online</button></>}
      <button type="button" onClick={() => setAdding(true)} className="ml-auto rounded text-primary hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">+ Add a machine</button>
    </div>
    {adding && createPortal(<ConnectSSHModal projectServer={server} onConnected={machine => void machineAdded(machine)} onClose={() => setAdding(false)} />, document.body)}
  </div>
}
