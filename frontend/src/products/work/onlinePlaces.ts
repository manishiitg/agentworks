import { sidebarRefused } from './sidebarRead'
import { randomUUID } from '../../utils/randomUUID'
import { agentApi } from '../../services/api'
import type { AgentProfileSideChat } from '../../services/api-types'
import { listOnlinePlaceMachines, type OnlinePlace } from '../../services/desktopConnections'
import { hasDesktopConnections, saveOnlinePlace, useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { getRawActiveWorkspaceId } from '../../stores/useWorkspaceConnectionStore'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'
import { desktopLabels } from '../../utils/desktopPlatform'
import { remoteProjectConnection } from '../../utils/remoteSessions'
import { CREW_PRODUCT } from './projectProduct'
import { listProjectSideChats } from './sideChatListCache'
import { createSSHChat, listSSHChats, type LinkedSSHProject, type SSHMachineChoice } from './sshChatPlaces'
import { workSideChatKey } from './workTabs'
import { createWorkSession } from './workSessions'

// An online project's agents on this Mac or the person's SSH machines (#6952). Each place is a project of the person's
// own there; this Mac remembers which online project it belongs to, and its chats list in that project.

/** The company server an open online project lives on, when this Mac app reaches it; undefined for every other project. */
export function onlineHostServer(projectId?: string) {
  if (!hasDesktopConnections() || getRawActiveWorkspaceId() !== 'local') return undefined
  const id = remoteProjectConnection(projectId)
  if (!id) return undefined
  const state = useConnectedWorkStore.getState()
  const conn = state.connections.find(item => item.id === id && item.kind !== 'ssh')
  if (!conn) return undefined
  // A server relay twin of a paired Mac or SSH machine project is not a server-hosted project (#7236).
  const invProject = projectId ? state.inventory[id]?.projects?.find(item => item.id === projectId) : undefined
  if (invProject?.location === 'mac') return undefined
  return conn
}

function placesOf(projectId: string): OnlinePlace[] {
  const server = onlineHostServer(projectId)
  return server ? useConnectedWorkStore.getState().onlinePlaces.filter(place => place.connection === server.id && place.online_project === projectId) : []
}

/** The folder used last on this Mac (no machine) or on that SSH machine, for a new agent of this online project. */
export function lastOnlinePlace(projectId: string, machine?: string): OnlinePlace | undefined {
  return placesOf(projectId).filter(place => (place.machine || '') === (machine || '')).at(-1)
}

const machineName = (connectionId?: string) => useConnectedWorkStore.getState().connections.find(item => item.id === connectionId)?.name || connectionId || ''

const linkedTo = (place: OnlinePlace): LinkedSSHProject => ({
  id: place.place_project, name: place.name || machineName(place.machine), connectionId: place.machine || '', machineName: machineName(place.machine), folder: place.folder || undefined,
})

/** The person's SSH machines a new agent of this online project may run on; linked is the folder used there last. */
export async function listOnlinePlaceChoices(projectId: string): Promise<SSHMachineChoice[]> {
  const server = onlineHostServer(projectId)
  if (!server || !useConnectedWorkStore.getState().connections.some(item => item.kind === 'ssh')) return []
  const { machines } = await listOnlinePlaceMachines(server.id, projectId)
  return (machines || []).map(machine => {
    const last = lastOnlinePlace(projectId, machine.connection_id)
    return { connectionId: machine.connection_id, machineName: machineName(machine.connection_id), unreachable: machine.unreachable, linked: last ? [linkedTo(last)] : [] }
  })
}

/** Of a place's chats, the ones that belong to the online project: all of a project made for it; of a project the person
 * already had, those started from here and their forks. */
export function placeChats<T extends { conversation_key: string; forked_from?: string }>(place: Pick<OnlinePlace, 'whole' | 'chats'>, rows: T[]): T[] {
  if (place.whole) return rows
  const mine = new Set(place.chats || [])
  for (let size = -1; size !== mine.size;) {
    size = mine.size
    for (const row of rows) if (row.forked_from && mine.has(row.forked_from)) mine.add(row.conversation_key)
  }
  return rows.filter(row => mine.has(row.conversation_key))
}

// A place's last chat list on this Mac, kept through a failed read.
const lastMacChats = new Map<string, AgentProfileSideChat[]>()

/** The person's chats of an online project that run on this Mac or their machines; empty for every other project. */
export async function onlinePlaceSideChats(profileId: string, projectId: string): Promise<AgentProfileSideChat[]> {
  const places = placesOf(projectId)
  if (places.length === 0) return []
  const identity = captureChatIdentity()
  const lists = await Promise.all(places.map(async place => {
    if (place.kind === 'ssh') return placeChats(place, await listSSHChats(profileId, projectId, [linkedTo(place)]))
    const kept = `${identity}:${place.place_project}`
    try {
      const rows = await listProjectSideChats(profileId, place.place_project, false, true)
      lastMacChats.set(kept, rows)
    } catch (cause) {
      if (sidebarRefused(cause)) lastMacChats.delete(kept)
      console.warn('[CREW_PLACE]', { event: 'mac_list_failed', project: projectId, target_project: place.place_project, reason: cause instanceof Error ? cause.message : 'unreachable' })
    }
    return placeChats(place, lastMacChats.get(kept) ?? [])
      .filter(row => row.session_id && row.can_write !== false)
      .map(row => ({
        ...row, is_default_agent: false, chat_location: undefined, agent_id: undefined, tab_owner_id: '', tab_owner_name: '', can_write: true,
        online_project: { id: place.place_project, name: place.name || desktopLabels().ThisComputer, connection: '', kind: 'mac' as const, folder: place.folder || undefined },
      }))
  }))
  return isChatIdentityCurrent(identity) ? lists.flat() : []
}

/**
 * Starts an empty chat of an online project on this Mac, or on a machine, and returns its conversation key. With a folder
 * ('new' or a path) it runs there, in that folder's own project; without one it runs where the last one did.
 */
export async function startAtOnlinePlace(projectId: string, projectName: string, machine: SSHMachineChoice | undefined, folder?: 'new' | string): Promise<string> {
  const server = onlineHostServer(projectId)
  if (!server) throw new Error('This project isn’t online, or this Mac isn’t signed in to its server.')
  let place = folder ? undefined : lastOnlinePlace(projectId, machine?.connectionId)
  if (!place) {
    const made = await createWorkSession(projectName, '', CREW_PRODUCT, undefined, !folder || folder === 'new' ? undefined : folder, undefined, machine?.connectionId, machine ? folder === 'new' : undefined)
    place = {
      connection: server.id, online_project: projectId, kind: machine ? 'ssh' : 'mac', ...(machine ? { machine: machine.connectionId } : {}),
      place_project: made.id, name: made.title, folder: made.folder || (folder === 'new' ? undefined : folder), whole: !made.existing,
    }
  }
  // Saved before the chat: the app then knows which requests belong to this Mac (remoteSessions.ts).
  await saveOnlinePlace(server.id, place)
  let key: string
  if (machine) key = (await createSSHChat('work', linkedTo(place))).conversation_key
  else key = (await agentApi.resolveAgentProfileConversation('work', { conversation_key: workSideChatKey(place.place_project, randomUUID().slice(0, 8)) })).conversation_key
  if (!place.whole) await saveOnlinePlace(server.id, { ...place, chats: [key] })
  console.info('[CREW_PLACE]', { event: 'new_agent_place', project: projectId, place: place.kind, target_project: place.place_project, connection: machine?.connectionId || '', whole: Boolean(place.whole) })
  return key
}

/** A chat imported into a place: a project the person already had lists only the chats brought in from here. */
export async function keepOnlinePlaceChat(projectId: string, placeProject: string, key: string): Promise<void> {
  const place = placesOf(projectId).find(item => item.place_project === placeProject && !item.whole)
  if (place) await saveOnlinePlace(place.connection, { ...place, chats: [key] })
}
