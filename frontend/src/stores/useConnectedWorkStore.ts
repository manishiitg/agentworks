import { useEffect } from 'react'
import { create } from 'zustand'
import { useSidebarExpansionStore } from './useSidebarExpansionStore'
import { connectionDisplayName } from '../utils/connectedWorkPresentation'
import { desktopRequest, postOnlinePlace, type DesktopConnection, type DesktopInventory, type DesktopProject, type OnlinePlace } from '../services/desktopConnections'
import { agentApi, connectionApiBase, getAuthToken } from '../services/api'
import type { ActiveSessionInfo, HeaderSummaryResponse } from '../services/api-types'
import { connectionLiveFeed, liveFeed } from '../services/liveFeed'
import { captureChatIdentity, isChatIdentityCurrent } from '../utils/chatIdentity'
import { cancelWakeRefresh, scheduleWakeRefresh } from '../utils/wakeStagger'
import { setPlaceProjects, setSavedConnections, setServerProjectList } from '../utils/remoteSessions'
import { getRawActiveWorkspaceId, useWorkspaceConnectionStore } from './useWorkspaceConnectionStore'

export const localConnection: DesktopConnection = { id: 'local', name: 'Local', server: '' }
export const hasDesktopConnections = () => Boolean(window.electronAPI?.getDesktopConnection?.())
export type LocationActivity = { sessions: ActiveSessionInfo[]; status: DesktopInventory['status']; updatedAt?: number }
let directoryPending: Promise<void> | undefined
let activityPending: Promise<void> | undefined
let ownerIdentity = -1
// Screens mount, remount and regain focus often; a refresh that finished moments ago is reused instead of reloading
// every location again (each inventory read costs the server seconds).
const DIRECTORY_FRESH_MS = 30_000
const ACTIVITY_FRESH_MS = 5_000
let directoryAt = 0
let activityAt = 0
// Monotonic per-connection mutation counter so an older in-flight inventory read
// cannot overwrite an optimistic project create/rename/delete (#7242).
const inventoryMutationRev = new Map<string, number>()
function bumpInventoryRev(connectionId: string): number {
  const next = (inventoryMutationRev.get(connectionId) ?? 0) + 1
  inventoryMutationRev.set(connectionId, next)
  return next
}

type ConnectedWorkSet = (fn: (state: { activity: Record<string, LocationActivity> }) => { activity: Record<string, LocationActivity> }) => void
async function readActivity(id: string, identity: number, set: ConnectedWorkSet) {
  try {
    let result: HeaderSummaryResponse
    if (id === getRawActiveWorkspaceId()) {
      result = await agentApi.getHeaderSummary()
    } else {
      const response = await fetch(`${locationApiBase(id)}/api/header-summary`, {
        headers: { Authorization: `Bearer ${getAuthToken() || ''}` }, signal: AbortSignal.timeout(15_000),
      })
      if (!response.ok) throw Object.assign(new Error('Activity unavailable'), { status: response.status })
      result = await response.json()
    }
    if (isChatIdentityCurrent(identity)) set(state => ({ activity: { ...state.activity, [id]: {
      sessions: result.active_sessions || [], status: 'connected', updatedAt: Date.now(),
    } } }))
  } catch (error) {
    const code = (error as { status?: number; response?: { status?: number } }).status || (error as { response?: { status?: number } }).response?.status
    const status = code === 401 || code === 403 ? 'sign_in' : 'unavailable'
    if (isChatIdentityCurrent(identity)) set(state => ({ activity: { ...state.activity, [id]: {
      sessions: status === 'sign_in' ? [] : state.activity[id]?.sessions || [], updatedAt: state.activity[id]?.updatedAt, status,
    } } }))
  }
}

/** Connection-tagged navigation/activity only. Remote conversations never enter the chat store. */
export const useConnectedWorkStore = create<{
  identity: number
  connections: DesktopConnection[]
  /** Where this person's agents of online projects also run: this Mac and their machines (#6952). */
  onlinePlaces: OnlinePlace[]
  inventory: Record<string, DesktopInventory>
  activity: Record<string, LocationActivity>
  loaded: boolean
  error: string
  /** force: a server was just connected or disconnected; skip the freshness window. */
  refresh: (force?: boolean) => Promise<void>
  /** Read one connection's project inventory, optionally bypassing backend cache (#7242). */
  refreshConnectionInventory: (id: string, force?: boolean) => Promise<void>
  /** Immediately reflect a created or renamed project in that connection's menu inventory (#7242). */
  upsertProject: (connectionId: string, project: DesktopProject) => void
  /** Immediately remove a deleted project from that connection's menu inventory (#7242). */
  removeProject: (connectionId: string, projectId: string, kind?: DesktopProject['kind']) => void
  /** only: refresh just these connections (the others are kept live by their streams). */
  refreshActivity: (only?: (id: string) => boolean) => Promise<void>
  /** One network's agents changed: read its activity again, ignoring the shared freshness window. */
  refreshConnectionActivity: (id: string) => Promise<void>
}>(set => ({
  identity: captureChatIdentity(), connections: [localConnection], onlinePlaces: [], inventory: {}, activity: {}, loaded: false, error: '',
  refresh: async (force = false) => {
    if (!hasDesktopConnections()) return
    const identity = captureChatIdentity()
    if (ownerIdentity !== identity) {
      ownerIdentity = identity
      directoryPending = undefined; activityPending = undefined; directoryAt = 0; activityAt = 0
      inventoryMutationRev.clear()
      set({ identity, connections: [localConnection], onlinePlaces: [], inventory: {}, activity: {}, loaded: false, error: '' })
    }
    // A forced refresh (a machine was just added or removed) must not reuse a read that started before the change.
    if (directoryPending && !force) return directoryPending
    if (directoryPending) await directoryPending.catch(() => {})
    if (!force && Date.now() - directoryAt < DIRECTORY_FRESH_MS) return
    directoryAt = Date.now()
    const pending = (async () => {
      try {
        const data = await desktopRequest<{ connections: DesktopConnection[]; online_places?: OnlinePlace[] | null }>()
        if (!isChatIdentityCurrent(identity)) return
        setOnlinePlaces(data.online_places)
        const connections = [localConnection, ...data.connections.map(connection => ({ ...connection, name: useSidebarExpansionStore.getState().connectionNames[connection.id] || connectionDisplayName(connection) }))]
        const ids = new Set(connections.map(connection => connection.id))
        setSavedConnections([...ids])
        set(state => ({ connections, loaded: true, error: '',
          inventory: Object.fromEntries(Object.entries(state.inventory).filter(([id]) => ids.has(id))),
          activity: Object.fromEntries(Object.entries(state.activity).filter(([id]) => ids.has(id))),
        }))
        useWorkspaceConnectionStore.getState().setProfiles(connections.map(c => ({ id: c.id, name: c.name,
          type: c.id === 'local' ? 'local' : 'remote', apiBaseUrl: locationApiBase(c.id),
        })))
        // Inventory cards load independently; an unreachable server must not
        // delay the activity monitor's first reads on healthy connections.
        void Promise.allSettled(connections.map(async connection => {
          const revAtStart = inventoryMutationRev.get(connection.id) ?? 0
          let result: DesktopInventory
          try { result = await desktopRequest<DesktopInventory>(`/${connection.id}/inventory${force ? '?refresh=true' : ''}`) }
          catch { result = { projects: [], status: 'unavailable' } }
          if (!isChatIdentityCurrent(identity)) return
          // A newer create/rename/delete on this connection superseded this read (#7242).
          if ((inventoryMutationRev.get(connection.id) ?? 0) !== revAtStart) return
          // A server's own list says which projects live there (an unreachable server keeps what it said last).
          if (connection.id !== getRawActiveWorkspaceId() && result.status === 'connected') setServerProjectList(connection.id, (result.projects || []).map(project => project.id))
          // An unreachable server keeps its last rows (shown dimmed) so its projects do not vanish from the list (#4331).
          set(state => ({ inventory: { ...state.inventory, [connection.id]: result.status === 'connected' || !state.inventory[connection.id]?.projects?.length ? result : { ...state.inventory[connection.id], status: result.status } } }))
        }))
      } catch {
        directoryAt = 0
        if (isChatIdentityCurrent(identity)) set({ error: 'Could not load connections. Try again.' })
      }
    })()
    directoryPending = pending
    try { await pending } finally { if (directoryPending === pending) directoryPending = undefined }
  },
  refreshConnectionInventory: async (id, force = false) => {
    if (!hasDesktopConnections() || !id) return
    const identity = captureChatIdentity()
    if (ownerIdentity !== identity) return
    const revAtStart = inventoryMutationRev.get(id) ?? 0
    let result: DesktopInventory
    try { result = await desktopRequest<DesktopInventory>(`/${id}/inventory${force ? '?refresh=true' : ''}`) }
    catch { result = { projects: [], status: 'unavailable' } }
    if (!isChatIdentityCurrent(identity)) return
    if ((inventoryMutationRev.get(id) ?? 0) !== revAtStart) return
    if (id !== getRawActiveWorkspaceId() && result.status === 'connected') {
      setServerProjectList(id, (result.projects || []).map(project => project.id))
    }
    set(state => ({
      inventory: {
        ...state.inventory,
        [id]: result.status === 'connected' || !state.inventory[id]?.projects?.length
          ? result
          : { ...state.inventory[id], status: result.status },
      },
    }))
  },
  upsertProject: (connectionId, project) => {
    if (!connectionId || !project.id) return
    const identity = captureChatIdentity()
    if (ownerIdentity !== identity) ownerIdentity = identity
    bumpInventoryRev(connectionId)
    let nextProjects: DesktopProject[] = []
    set(state => {
      const existing = state.inventory[connectionId]
      const current = existing?.projects || []
      const matchIndex = current.findIndex(item => item.id === project.id && item.kind === project.kind)
      nextProjects = matchIndex >= 0
        ? current.map((item, idx) => idx === matchIndex ? { ...item, ...project } : item)
        : [project, ...current]
      return {
        identity,
        inventory: {
          ...state.inventory,
          [connectionId]: { projects: nextProjects, status: 'connected' },
        },
      }
    })
    if (connectionId !== getRawActiveWorkspaceId()) {
      setServerProjectList(connectionId, nextProjects.map(item => item.id))
    }
    if (hasDesktopConnections()) {
      void useConnectedWorkStore.getState().refreshConnectionInventory(connectionId, true)
    }
  },
  removeProject: (connectionId, projectId, kind = 'crew') => {
    if (!connectionId || !projectId) return
    const identity = captureChatIdentity()
    if (ownerIdentity !== identity) return
    bumpInventoryRev(connectionId)
    let nextProjects: DesktopProject[] = []
    set(state => {
      const existing = state.inventory[connectionId]
      const current = existing?.projects || []
      nextProjects = current.filter(item => !(item.id === projectId && item.kind === kind))
      return {
        inventory: {
          ...state.inventory,
          [connectionId]: existing ? { ...existing, projects: nextProjects } : { projects: nextProjects, status: 'connected' },
        },
      }
    })
    if (connectionId !== getRawActiveWorkspaceId()) {
      setServerProjectList(connectionId, nextProjects.map(item => item.id))
    }
    if (hasDesktopConnections()) {
      void useConnectedWorkStore.getState().refreshConnectionInventory(connectionId, true)
    }
  },
  refreshActivity: async only => {
    if (!hasDesktopConnections()) return
    const identity = captureChatIdentity()
    if (ownerIdentity !== identity || !useConnectedWorkStore.getState().loaded) await useConnectedWorkStore.getState().refresh()
    if (!isChatIdentityCurrent(identity)) return
    if (activityPending) return activityPending
    if (Date.now() - activityAt < ACTIVITY_FRESH_MS) return
    activityAt = Date.now()
    const pending = Promise.allSettled(useConnectedWorkStore.getState().connections
      .filter(connection => !only || only(connection.id))
      .map(connection => readActivity(connection.id, identity, set))).then(() => {})
    activityPending = pending
    try { await pending } finally { if (activityPending === pending) activityPending = undefined }
  },
  refreshConnectionActivity: async id => {
    if (!hasDesktopConnections()) return
    const identity = captureChatIdentity()
    if (ownerIdentity !== identity || !useConnectedWorkStore.getState().connections.some(connection => connection.id === id)) return
    await readActivity(id, identity, set)
  },
}))

function setOnlinePlaces(places?: OnlinePlace[] | null) {
  setPlaceProjects((places || []).filter(place => place.kind === 'mac').map(place => place.place_project))
  useConnectedWorkStore.setState({ onlinePlaces: places || [] })
}

/** Remembers where a new agent of an online project runs (#6952); every screen knows it from then on. */
export async function saveOnlinePlace(connectionId: string, place: OnlinePlace): Promise<void> {
  const identity = captureChatIdentity()
  const saved = await postOnlinePlace(connectionId, place)
  if (isChatIdentityCurrent(identity)) setOnlinePlaces(saved.online_places)
}

// Every screen that shows other networks (menu, activity panel, Home) shares one set of readers. Each network's own
// live stream says when its agents change (owner, 20 Nov, #3383: status on every network shows at once, not after a
// 10 s poll); a network whose stream is down is polled every 10 s, every network again each minute and on focus.
const ACTIVITY_POLL_MS = 10_000
const DIRECTORY_POLL_MS = 60_000
// A machine still connecting (just after the app starts, or after a drop) is asked about this often until it settles.
const SETTLING_POLL_MS = 2_000
// A busy server sends many "sessions changed" notices: read its activity at most this often.
const LIVE_READ_MIN_MS = 2_000
let pollSubscribers = 0
let stopPolling: (() => void) | undefined
const feedFor = (id: string) => id === getRawActiveWorkspaceId() ? liveFeed : connectionLiveFeed(locationApiBase(id))

const settling = (connection: DesktopConnection) => connection.kind === 'ssh' && (connection.ssh_state === 'connecting' || connection.ssh_state === 'reconnecting')
let settlingPending = false
/** Reads only the connection list while a machine is connecting; everything else is read again once one has settled. */
async function readSettlingMachines() {
  const waiting = new Set(useConnectedWorkStore.getState().connections.filter(settling).map(connection => connection.id))
  if (!waiting.size || settlingPending) return
  settlingPending = true
  try {
    const data = await desktopRequest<{ connections: DesktopConnection[] }>()
    if (data.connections.some(connection => waiting.has(connection.id) && !settling(connection))) await useConnectedWorkStore.getState().refresh(true)
  } catch { /* The next read tries again. */ } finally { settlingPending = false }
}

/** Keep one live stream open per connected network while any screen shows them; returns a stop function. */
function watchConnectionStreams(): () => void {
  const streams = new Map<string, () => void>()
  const timers = new Map<string, number>()
  const lastRead = new Map<string, number>()
  const read = (id: string) => {
    timers.delete(id)
    if (document.hidden) return // focus reads every network again
    lastRead.set(id, Date.now())
    void useConnectedWorkStore.getState().refreshConnectionActivity(id)
  }
  const changed = (id: string) => () => {
    if (timers.has(id)) return
    timers.set(id, window.setTimeout(() => read(id), Math.max(0, (lastRead.get(id) ?? 0) + LIVE_READ_MIN_MS - Date.now())))
  }
  const sync = () => {
    const ids = new Set(connectedLocations(useConnectedWorkStore.getState()).map(connection => connection.id))
    for (const [id, stop] of streams) if (!ids.has(id)) { stop(); streams.delete(id); window.clearTimeout(timers.get(id)); timers.delete(id) }
    for (const id of ids) if (!streams.has(id)) streams.set(id, feedFor(id).subscribe(['sessions'], null, changed(id)))
  }
  sync()
  const unsubscribe = useConnectedWorkStore.subscribe((state, previous) => { if (state.connections !== previous.connections) sync() })
  return () => {
    unsubscribe()
    streams.forEach(stop => stop()); streams.clear()
    timers.forEach(timer => window.clearTimeout(timer)); timers.clear()
  }
}

export function useConnectedWorkPolling(enabled = true) {
  useEffect(() => {
    if (!enabled || !hasDesktopConnections()) return
    const store = useConnectedWorkStore.getState
    if (pollSubscribers++ === 0) {
      const notLive = (id: string) => feedFor(id).getStatus() !== 'live'
      const activity = () => { if (!document.hidden) void store().refreshActivity(notLive) }
      const directory = () => { if (!document.hidden) { void store().refresh(); void store().refreshActivity() } }
      const nudgeSSHIfNeeded = (forceAll = false) => {
        const snapshot = store()
        const shouldNudge = forceAll
          ? snapshot.connections.some(c => c.kind === 'ssh')
          : snapshot.connections.some(c => c.kind === 'ssh' && snapshot.inventory[c.id]?.status !== 'connected')
        if (shouldNudge) void desktopRequest('/ssh/reconnect', 'POST').catch(() => {})
      }
      const machines = () => { if (!document.hidden) void readSettlingMachines() }
      const focus = () => {
        scheduleWakeRefresh('connected-work:focus', () => {
          nudgeSSHIfNeeded(false)
          void store().refresh()
          void store().refreshActivity()
        }, 200)
      }
      const online = () => { nudgeSSHIfNeeded(true); void store().refresh(true); void store().refreshActivity() }
      void store().refresh().then(() => store().refreshActivity())
      const stopStreams = watchConnectionStreams()
      const timers = [window.setInterval(activity, ACTIVITY_POLL_MS), window.setInterval(directory, DIRECTORY_POLL_MS), window.setInterval(machines, SETTLING_POLL_MS)]
      window.addEventListener('focus', focus)
      window.addEventListener('online', online)
      stopPolling = () => { cancelWakeRefresh('connected-work:focus'); stopStreams(); timers.forEach(window.clearInterval); window.removeEventListener('focus', focus); window.removeEventListener('online', online) }
    }
    return () => { if (--pollSubscribers === 0) { stopPolling?.(); stopPolling = undefined } }
  }, [enabled])
}

export function locationApiBase(id: string): string { return connectionApiBase(id) }

const noActivity: Record<string, LocationActivity> = {}
const localOnly = [localConnection]
// An account switch may render before the refresh effect runs. Never paint the
// departing account's cached locations/activity during that first frame.
export const connectedLocations = (state: ReturnType<typeof useConnectedWorkStore.getState>) => isChatIdentityCurrent(state.identity) ? state.connections : localOnly
export const connectedActivity = (state: ReturnType<typeof useConnectedWorkStore.getState>) => isChatIdentityCurrent(state.identity) ? state.activity : noActivity
