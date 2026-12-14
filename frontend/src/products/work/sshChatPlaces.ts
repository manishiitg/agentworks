import { randomUUID } from '../../utils/randomUUID'
import api, { getAuthToken, getDesktopApiBaseUrl } from '../../services/api'
import type { AgentProfileSideChat } from '../../services/api-types'
import { hasDesktopConnections, useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { getRawActiveWorkspaceId } from '../../stores/useWorkspaceConnectionStore'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'
import { registerRemoteProject, registerRemoteSession } from '../../utils/remoteSessions'
import { isLocalDeployment } from '../productSurfaceConfig'
import { notifyLinkedProjectsChanged, type CrewLinkedProjectItem, type CrewLinkedProjectsResponse } from './WorkLinkedProjectsPanel'
import { createWorkSession } from './workSessions'
import { onMacRemoteControl, registerMachineTeamTab } from './teamApi'
import { CREW_PRODUCT } from './projectProduct'

export interface LinkedSSHProject {
  id: string
  name: string
  connectionId: string
  machineName: string
  workspacePath?: string
  /** Where its files are on the machine, when known. */
  folder?: string
  /** How this Mac names the machine's chats to its Team (from the Mac's backend). */
  teamTabPrefix?: string
}

/** A connected SSH machine New agent can use, and its folders this project already uses (linked projects there). */
export interface SSHMachineChoice {
  connectionId: string
  machineName: string
  unreachable?: boolean
  linked: LinkedSSHProject[]
}

/**
 * Linked projects on connected SSH machines for a local Mac project (#6730, #6396).
 * Uses the existing Linked Projects API and matches each linked entry's connection_id
 * against the Mac's connected `kind === 'ssh'` machines.
 */
export async function listLinkedSSHProjects(
  projectId: string,
  workspace = getRawActiveWorkspaceId(),
): Promise<LinkedSSHProject[]> {
  const { data, sshById } = await readSSHPlaces(projectId, workspace)
  return [...sshById.values()].flatMap(conn => projectsOn(data?.linked_projects, conn))
}

/** The SSH machines New agent may use for this project (the server decides: same company only), linked or not. */
export async function listSSHMachineChoices(
  projectId: string,
  workspace = getRawActiveWorkspaceId(),
): Promise<SSHMachineChoice[]> {
  const { data, sshById } = await readSSHPlaces(projectId, workspace, true)
  return (data?.ssh_machines || []).flatMap(machine => {
    const conn = sshById.get(machine.connection_id)
    return conn ? [{
      connectionId: conn.id,
      machineName: (conn.name || conn.id).trim(),
      unreachable: machine.unreachable,
      linked: projectsOn(data?.linked_projects, conn).filter(hasOwnFolder),
    }] : []
  })
}

async function readSSHPlaces(projectId: string, workspace: string, withMachines = false) {
  // A phone on this Mac's Remote Control has no connections of its own: the Mac says which machines are linked (#6758).
  const remoteControl = Boolean(projectId) && onMacRemoteControl(workspace)
  const connections = projectId && isLocalDeployment() && hasDesktopConnections() && workspace === 'local' ? useConnectedWorkStore.getState().connections : []
  const sshById = new Map<string, { id: string; name: string }>(connections.filter(conn => conn.kind === 'ssh').map(conn => [conn.id, conn]))
  if (sshById.size === 0 && !remoteControl) return { sshById }
  const { data } = await api.get<CrewLinkedProjectsResponse>(
    `/api/crews/${encodeURIComponent(projectId)}/linked-projects`,
    { skipSessionContext: true, params: withMachines ? { ssh_machines: 1 } : { saved_only: 1 } },
  )
  if (remoteControl) {
    for (const item of data.linked_projects || []) {
      if (item.connection_id && item.workspace_path.startsWith('machine:ssh:')) sshById.set(item.connection_id, { id: item.connection_id, name: item.machine_name || item.name })
    }
  }
  return { data, sshById }
}

const projectsOn = (items: CrewLinkedProjectItem[] | undefined, conn: { id: string; name: string }): LinkedSSHProject[] =>
  (items || []).filter(item => item.id && item.connection_id === conn.id).map(item => ({
    id: item.id,
    name: (item.name || item.id).trim(),
    connectionId: conn.id,
    machineName: (item.machine_name || conn.name || conn.id).trim(),
    // Its folder on the machine, never the link's own machine:… reference: that became the project's folder here, so
    // its Files, Terminal and Preview asked this Mac and were refused (#6771).
    workspacePath: item.remote_workspace_path || undefined,
    folder: item.folder || undefined,
    teamTabPrefix: item.team_tab_prefix || undefined,
  }))

/** False for a project made without choosing a folder (#6754): it sits in AgentWorks' own hidden storage there, which is
 * never a folder to offer. Its chats still list in this project. */
const hasOwnFolder = (item: LinkedSSHProject) => !(item.folder && item.workspacePath && item.folder.endsWith(`/${item.workspacePath}`))

/**
 * Uses a folder on an SSH machine for this Mac project's chats (#6754): a path on it, or 'new' for a folder AgentWorks
 * makes there. The machine makes the folder's project, or returns the one it already holds; it is linked here unless
 * it already is, so its chats list in this project.
 */
export async function linkSSHMachineFolder(
  projectId: string,
  projectName: string,
  machine: SSHMachineChoice,
  folder: 'new' | string,
): Promise<LinkedSSHProject> {
  const made = await createWorkSession(projectName, '', CREW_PRODUCT, undefined, folder === 'new' ? undefined : folder, undefined, machine.connectionId, folder === 'new')
  const linked = machine.linked.find(item => item.id === made.id)
  console.info('[CREW_PLACE]', { event: 'machine_folder', project: projectId, connection: machine.connectionId, target_project: made.id, folder: linked ? 'already_used' : made.existing ? 'existing_project' : folder === 'new' ? 'new' : 'chosen' })
  if (linked) return linked
  const target: LinkedSSHProject = { id: made.id, name: made.title, connectionId: machine.connectionId, machineName: machine.machineName, workspacePath: made.workspacePath, folder: made.folder || (folder === 'new' ? undefined : folder) }
  const { data } = await api.post<CrewLinkedProjectsResponse>(
    `/api/crews/${encodeURIComponent(projectId)}/linked-projects`,
    { workspace_path: `machine:ssh:${machine.connectionId}:${target.id}`, folder: target.folder },
    { skipSessionContext: true },
  )
  notifyLinkedProjectsChanged(projectId, data)
  return target
}

/**
 * Tunnel-state reason from `/api/desktop-connections` (via `useConnectedWorkStore`),
 * never the generic 502 proxy text (#6730).
 */
export function sshConnectionUnavailableReason(connectionId?: string): string | undefined {
  if (!connectionId || onMacRemoteControl()) return undefined
  const conn = useConnectedWorkStore.getState().connections.find(item => item.id === connectionId && item.kind === 'ssh')
  if (!conn) return 'This SSH machine is no longer connected.'
  const err = conn.ssh_error?.trim()
  if (err) return err
  const name = conn.name || connectionId
  if (conn.ssh_state === 'connecting') return `Connecting to ${name}…`
  if (conn.ssh_state === 'reconnecting') return `Reconnecting to ${name}…`
  if (conn.ssh_state === 'offline') return `${name} is offline. Check the SSH tunnel in Settings → Servers.`
  return undefined
}

/**
 * Lists the person's own chats on SSH machines linked to this Mac project (#6730).
 * Each chat registers its own remote project and session so requests route to the
 * SSH machine over `/api/connections/<id>/...`, while the Mac project stays local.
 * Their owner may share them with the Mac project's Team, which reaches them through this Mac (#6758).
 */
export async function sshAgentSideChats(
  profileId: string,
  projectId: string,
  workspace = getRawActiveWorkspaceId(),
): Promise<AgentProfileSideChat[]> {
  const identity = captureChatIdentity()
  const linked = await listLinkedSSHProjects(projectId, workspace)
  return isChatIdentityCurrent(identity) ? listSSHChats(profileId, projectId, linked) : []
}

// Each machine project's last chat list: a machine that can't be reached for a moment keeps its rows in the menu.
const lastMachineChats = new Map<string, AgentProfileSideChat[]>()

/** The person's own chats in these projects on SSH machines, as rows of the project open here. */
export async function listSSHChats(profileId: string, projectId: string, linked: LinkedSSHProject[]): Promise<AgentProfileSideChat[]> {
  if (linked.length === 0) return []
  const identity = captureChatIdentity()
  const headers = { Authorization: `Bearer ${getAuthToken() || ''}` }
  const connections = useConnectedWorkStore.getState().connections
  const out: AgentProfileSideChat[] = []
  for (const target of linked) {
    registerRemoteProject(target.id, target.connectionId, target.workspacePath)
    const kept = JSON.stringify([identity, profileId, projectId, target.connectionId, target.id])
    const conn = connections.find(item => item.id === target.connectionId)
    if (conn?.ssh_state === 'offline') {
      console.info('[CREW_PLACE]', { event: 'ssh_list_skipped', project: projectId, target_project: target.id, connection: target.connectionId, reason: 'tunnel_offline' })
      out.push(...lastMachineChats.get(kept) ?? [])
      continue
    }
    const base = `${getDesktopApiBaseUrl()}/api/connections/${encodeURIComponent(target.connectionId)}`
    try {
      const reply = await fetch(
        `${base}/api/agent-profiles/${encodeURIComponent(profileId)}/side-chats?project_id=${encodeURIComponent(target.id)}`,
        { headers },
      )
      if (!isChatIdentityCurrent(identity)) return []
      if (reply.status >= 500) throw new Error('unreachable')
      const found: AgentProfileSideChat[] = []
      const rows = reply.ok ? (await reply.json()) as AgentProfileSideChat[] : []
      lastMachineChats.set(kept, found)
      for (const row of rows || []) {
        if (!row.session_id || !row.conversation_key || row.can_write === false) continue
        registerRemoteSession(row.session_id, target.connectionId)
        const tabId = row.conversation_key.split(':chat:')[1]
        if (target.teamTabPrefix && tabId) registerMachineTeamTab(row.conversation_key, target.teamTabPrefix + tabId)
        found.push({
          ...row,
          is_default_agent: false,
          chat_location: undefined,
          agent_id: undefined,
          tab_owner_id: '',
          tab_owner_name: '',
          can_write: true,
          online_project: {
            id: target.id,
            name: target.name,
            connection: target.connectionId,
            kind: 'ssh',
            machineName: target.machineName,
            folder: target.folder,
          },
        })
      }
      out.push(...found)
    } catch {
      out.push(...lastMachineChats.get(kept) ?? [])
      // Unreachable tunnel is surfaced via sshConnectionUnavailableReason when selected.
    }
  }
  return out
}

/**
 * Creates a new chat directly on a linked SSH machine project (#6730).
 * Registers the remote project and newly created session so requests route to the
 * SSH machine over `/api/connections/<id>/...` without changing the Mac project.
 */
export async function createSSHChat(
  profileId: string,
  target: LinkedSSHProject,
  requestedName?: string,
): Promise<{ conversation_key: string; session_id: string; name: string }> {
  registerRemoteProject(target.id, target.connectionId, target.workspacePath)
  const trimmed = (requestedName || '').trim()
  const key = `${target.id}:chat:${randomUUID().slice(0, 8)}`
  const base = `${getDesktopApiBaseUrl()}/api/connections/${encodeURIComponent(target.connectionId)}`
  const reply = await fetch(
    `${base}/api/agent-profiles/${encodeURIComponent(profileId)}/conversation`,
    {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        Authorization: `Bearer ${getAuthToken() || ''}`,
      },
      body: JSON.stringify({
        conversation_key: key,
        ...(trimmed ? { name: trimmed } : {}),
      }),
    },
  )
  if (!reply.ok) {
    const tunnelReason = sshConnectionUnavailableReason(target.connectionId)
    throw new Error(tunnelReason || `Could not start a chat on ${target.machineName}.`)
  }
  const conv = (await reply.json()) as { conversation_key?: string; session_id?: string }
  if (!conv?.session_id) {
    throw new Error(`Could not start a chat on ${target.machineName}.`)
  }
  registerRemoteSession(conv.session_id, target.connectionId)
  return {
    conversation_key: conv.conversation_key || key,
    session_id: conv.session_id,
    name: trimmed || 'New chat',
  }
}
