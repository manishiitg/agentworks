import { useEffect, useState } from 'react'
import { createPortal } from 'react-dom'
import type { OnlineProjectRef } from '../../services/api-types'
import { useChatStore } from '../../stores/useChatStore'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { closeWorkspaceChatTab } from '../../utils/closeWorkspaceChatTab'
import { desktopLabels } from '../../utils/desktopPlatform'
import { TID } from '../../testids'
import { AGENT_START_OPTION_EVENT, type AgentStartOption } from './agentStartOption'
import { ConnectSSHModal } from './ConnectSSHModal'
import { FolderChoice } from './FolderChoice'
import { PlaceCards, type PlaceCard } from './PlaceCards'
import { createSSHChat, linkSSHMachineFolder, listSSHMachineChoices, sshConnectionUnavailableReason, type SSHMachineChoice } from './sshChatPlaces'
import { createOnlineAgent, createOnlineProjectForMac, forgetOnlineProjects, teamChanged, teamFailure, useTeamTab, type TeamTarget } from './teamApi'
import { LINKED_PROJECTS_CHANGED_EVENT } from './WorkLinkedProjectsPanel'

type AgentPlace = PlaceCard & { machine?: SSHMachineChoice; onlineProject?: string }

/** Where a new agent of a project on this Mac may run: here, its Team's online projects, the machines it may use. */
function useAgentPlaces(projectId: string) {
  const teamState = useTeamTab(projectId)
  // This Mac's own project: paired with its Team (localProject) or the Mac app's project before pairing (unbound).
  const onThisMac = Boolean(teamState.target?.localProject || teamState.unbound)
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
  const places: AgentPlace[] = !onThisMac ? [] : [
    { id: 'mac', kind: 'mac', name: labels.ThisComputer, line: `While ${labels.yourComputer} is on` },
    ...online.map(item => ({ id: `online:${item.project_id}`, kind: 'online' as const, name: online.length > 1 ? `Online · ${item.name}` : 'Online', line: away, onlineProject: item.project_id })),
    ...(online.length === 0 && teamState.target?.connection ? [{ id: 'online:new', kind: 'online' as const, name: 'Online', line: away }] : []),
    ...machines.map(machine => {
      const connected = useConnectedWorkStore.getState().connections.some(item => item.id === machine.connectionId && item.ssh_state === 'online')
      const reason = (connected ? undefined : sshConnectionUnavailableReason(machine.connectionId)) || (machine.unreachable ? `${machine.machineName} can’t be reached right now.` : undefined)
      return { id: `ssh:${machine.connectionId}`, kind: 'ssh' as const, name: machine.machineName, line: reason || away, unavailable: Boolean(reason), machine }
    }),
  ]
  return { places, target: teamState.target, server, setMachines }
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
 * there, which takes this one's place. Shown until the first message, for a project on this Mac.
 */
export function AgentPlaces({ tabId, projectId, projectName, current }: { tabId: string; projectId: string; projectName: string; current?: OnlineProjectRef }) {
  const { places, target, server, setMachines } = useAgentPlaces(projectId)
  const [picked, setPicked] = useState<string>()
  const [busy, setBusy] = useState<string>()
  const [adding, setAdding] = useState(false)
  if (places.length === 0) return null
  const here = !current ? 'mac' : current.kind === 'ssh' ? `ssh:${current.connection}` : `online:${current.id}`
  const chosen = picked ?? here
  const start = async (place: AgentPlace, folder?: string) => {
    if (busy) return
    setPicked(undefined)
    setBusy(place.id)
    try {
      if (place.kind === 'mac') {
        await new Promise<void>(done => window.dispatchEvent(new CustomEvent<AgentStartOption>(AGENT_START_OPTION_EVENT, { detail: { projectId, tabId, option: 'mac', done } })))
        return
      }
      const key = await startElsewhere(projectId, projectName, target, place, folder)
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
    if (id === 'online:new' || (place.machine && place.machine.linked.length === 0)) { setPicked(id); return }
    void start(place)
  }
  const machineAdded = async (machine: { id: string; name: string }) => {
    setAdding(false)
    try {
      await useConnectedWorkStore.getState().refresh(true)
      const machines = await listSSHMachineChoices(projectId)
      setMachines(machines)
      if (machines.some(item => item.connectionId === machine.id)) setPicked(`ssh:${machine.id}`)
      else useChatStore.getState().addToast(`${machine.name} uses another company’s server, so it can’t run ${projectName} chats.`, 'error')
    } catch (cause) { useChatStore.getState().addToast(teamFailure(cause).message, 'error') }
  }
  const at = places.find(item => item.id === chosen)
  const folder = at?.machine && chosen === here ? current?.folder ?? null : null
  return <div className="w-full max-w-xl" data-testid={TID.AGENT_PLACES}>
    <p className="mb-1.5 text-xs text-muted-foreground">Runs on</p>
    <PlaceCards places={places} value={chosen} busy={busy} onPick={pick} />
    <div className="mt-2 flex min-h-7 flex-wrap items-center gap-2 text-xs text-muted-foreground">
      {at?.machine && !busy && <><span>Folder on {at.name}</span>
        <FolderChoice key={at.id} value={folder} onChange={next => { void start(at, next) }} connection={at.machine.connectionId} machineName={at.name} newFolderName={projectName} newFolderLine={`named “${projectName}”`} /></>}
      {chosen === 'online:new' && at && !busy && <><span>Makes “{projectName} online” on the server.</span>
        <button type="button" onClick={() => void start(at)} className="rounded-md bg-primary px-2.5 py-1 text-primary-foreground hover:opacity-90 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">Start online</button></>}
      <button type="button" onClick={() => setAdding(true)} className="ml-auto rounded text-primary hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">+ Add a machine</button>
    </div>
    {adding && createPortal(<ConnectSSHModal projectServer={server} onConnected={machine => void machineAdded(machine)} onClose={() => setAdding(false)} />, document.body)}
  </div>
}
