import type {
  DesktopInventoryResponse as WireDesktopInventoryResponse,
  DesktopProject as WireDesktopProject,
} from '../generated/sidebar'
import { admissionWindowHeaders } from '../utils/chatDeliveryTelemetry'
import { getDesktopApiBaseUrl, getAuthToken, getLocalApiBaseUrl } from './api'
import type { AuthUser } from './api'

export type DesktopSSHInfo = {
  target: string
  port?: number
  remote_user?: string
  remote_home?: string
  remote_sock?: string
  remote_arch?: string
  service_mgr?: string
  /** The key file this machine connects with (#6304); none means the Mac's usual keys. Only the path is saved. */
  identity_file?: string
}

export type SSHSandboxStatus = {
  level: 'full' | 'reduced' | string
  reason: string
  fix_command?: string
}

export type SSHPreviewPort = {
  port: number
  process?: string
}

export type SSHPreviewForward = {
  connection_id: string
  remote_port: number
  local_port: number
  url: string
}

export type RemoteMachineTransport = 'ssh' | 'server'

export type SSHMachineHealth = {
  machine_id?: string
  cpu_percent: number
  mem_used_bytes: number
  mem_total_bytes: number
  disk_used_percent: number
  disk_free_bytes: number
  disk_total_bytes: number
  active_chats: number
  service_mgr?: string
  uptime_seconds: number
  version?: string
}

export type SSHMachineLogs = {
  service: string
  lines: number
  text: string
}

export type DesktopConnection = {
  id: string
  name: string
  server: string
  kind?: 'server' | 'ssh' | string
  machine_id?: string
  transport?: RemoteMachineTransport
  relay_server_id?: string
  ssh?: DesktopSSHInfo
  accent_color?: string
  ssh_state?: 'connecting' | 'online' | 'reconnecting' | 'offline' | string
  ssh_error?: string
  /** The machine keeps its own connection to the company server, so its agents answer with this Mac off. */
  company_online?: boolean
  sandbox?: SSHSandboxStatus
  user?: AuthUser
}

export type SSHConfigHost = {
  alias: string
  hostname?: string
  user?: string
  port?: number
  identity_file?: string
  proxy_jump?: string
}

export type SSHExistingUser = {
  username: string
  home: string
}

export type SSHProbeResult = {
  status: 'ready' | 'unsupported' | 'auth_required' | 'host_key_changed' | 'unreachable' | 'key_permissions'
  auth_reason?: 'host_key' | 'password_or_2fa'
  error?: string
  os?: string
  arch?: string
  go_arch?: string
  uid: number
  user?: string
  home?: string
  hostname?: string
  is_root: boolean
  service_mgr?: 'systemd' | 'tmux' | ''
  socket_exists: boolean
  installed: boolean
  existing_users?: SSHExistingUser[]
  default_new_user?: string
  suggested_name?: string
  detected_clis?: string[]
  missing_deps?: string[]
  recommended_mode?: 'connect_existing' | 'normal_user' | 'root_bootstrap'
  /** A machine this Mac has not seen yet: its fingerprints, to trust it with one click. */
  host_keys?: SSHHostKey[]
}

export type SSHHostKey = { type: string; fingerprint: string }

export type SSHBootstrapStep = {
  id: string
  label: string
  status: 'pending' | 'running' | 'done' | 'skipped' | 'failed'
  detail?: string
}

export type SSHBootstrapJob = {
  job_id: string
  status: 'running' | 'done' | 'failed'
  steps: SSHBootstrapStep[]
  error?: string
  connection?: DesktopConnection
}

export type SSHAuthSession = {
  id: string
  status: 'running' | 'done' | 'failed'
  output?: string
  exit_code?: number
  error?: string
  /** What ssh is waiting for. */
  prompt?: 'host_key' | 'passphrase' | 'password' | 'code' | ''
  keep_signed_in?: boolean
  /** After a password sign-in, a key for this machine is being added. */
  adding_key?: boolean
  /** The key file to connect with from now on (the chosen one, or the one just added). */
  identity_file?: string
  key_added?: boolean
  key_error?: string
}

export type DesktopProject = WireDesktopProject
export type DesktopInventory = WireDesktopInventoryResponse

export async function desktopRequest<T>(path = '', method = 'GET', body?: unknown): Promise<T> {
  return desktopMachineRequest<T>(undefined, path, method, body)
}

/** Sends a desktop-connections request either to this Mac's local backend (when sshConnectionId is
 * empty) or to a connected SSH machine's own backend through the Mac proxy (#6402). */
export async function desktopMachineRequest<T>(sshConnectionId: string | undefined, path = '', method = 'GET', body?: unknown): Promise<T> {
  const prefix = sshConnectionId
    ? `${getDesktopApiBaseUrl()}/api/connections/${encodeURIComponent(sshConnectionId)}/api/desktop-connections`
    : `${getDesktopApiBaseUrl()}/api/desktop-connections`
  const response = await fetch(`${prefix}${path}`, {
    method, headers: { ...admissionWindowHeaders(), Authorization: `Bearer ${getAuthToken() || ''}`, 'Content-Type': 'application/json' },
    ...(body === undefined ? {} : { body: JSON.stringify(body) }),
  }).catch(() => { throw new Error('Could not reach the local app. Check that the backend is running, then try again.') })
  if (!response.ok) {
    const body = (await response.text()).trim()
    let message = ''
    try {
      const data = JSON.parse(body)
      if (typeof data.error === 'string') message = data.error
      else if (typeof data.error?.message === 'string') message = data.error.message
    } catch {
      // The local backend also uses plain-text validation errors.
      if (body && !body.startsWith('<')) message = body
    }
    message ||= response.status === 410 ? 'Sign-in expired. Try again.' : 'Could not complete this request. Try again.'
    throw new Error(`${message} (HTTP ${response.status})`)
  }
  return response.status === 204 ? undefined as T : response.json()
}

/** Where an online project's agents also run: a project of the person's own on this Mac or an SSH machine (#6952). */
export type OnlinePlace = {
  /** The company server, and the project there. */
  connection: string
  online_project: string
  kind: 'mac' | 'ssh'
  /** SSH: the machine's connection. */
  machine?: string
  place_project: string
  name?: string
  folder?: string
  /** Made for the online project: all its chats belong there and the left menu doesn't list it. */
  whole?: boolean
  chats?: string[]
}

export const listOnlinePlaceMachines = (connectionId: string, projectId: string) =>
  desktopRequest<{ machines?: { connection_id: string; unreachable?: boolean }[] | null }>(`/${encodeURIComponent(connectionId)}/online-places?online_project=${encodeURIComponent(projectId)}`)

/** Saves a place, or one more chat of one already saved; answers with every place this Mac knows. */
export const postOnlinePlace = (connectionId: string, place: OnlinePlace) =>
  desktopRequest<{ online_places?: OnlinePlace[] | null }>(`/${encodeURIComponent(connectionId)}/online-places`, 'POST', place)

export const startSSHServerSignIn = (sshConnectionId: string, server: string) =>
  desktopRequest<{ state: string; url: string }>(`/ssh/connections/${encodeURIComponent(sshConnectionId)}/server-sign-in`, 'POST', { server })

export const listSSHHosts = () =>
  desktopRequest<{ hosts: SSHConfigHost[]; ssh_available: boolean }>('/ssh/hosts')

export const probeSSHHost = (payload: { target: string; port?: number; linux_user?: string; identity_file?: string }) =>
  desktopRequest<SSHProbeResult>('/ssh/probe', 'POST', payload)

export const startSSHBootstrap = (payload: {
  target: string
  port?: number
  name?: string
  root_mode?: 'create_user' | 'use_existing'
  linux_user?: string
  install_deps?: boolean
  identity_file?: string
}) => desktopRequest<SSHBootstrapJob>('/ssh/bootstrap', 'POST', payload)

export const getSSHBootstrapJob = (jobId: string) =>
  desktopRequest<SSHBootstrapJob>(`/ssh/bootstrap/${encodeURIComponent(jobId)}`)

export const startSSHAuthSession = (payload: { target: string; port?: number; identity_file?: string; keep_signed_in?: boolean }) =>
  desktopRequest<SSHAuthSession>('/ssh/auth-sessions', 'POST', payload)

export const getSSHAuthSession = (id: string) =>
  desktopRequest<SSHAuthSession>(`/ssh/auth-sessions/${encodeURIComponent(id)}`)

export const sendSSHAuthInput = (id: string, input: string, keepSignedIn?: boolean) =>
  desktopRequest<void>(`/ssh/auth-sessions/${encodeURIComponent(id)}/input`, 'POST', { input, ...(keepSignedIn === undefined ? {} : { keep_signed_in: keepSignedIn }) })

/** "Fix it": make a chosen key file readable only by you. */
export const fixSSHKeyPermissions = (identityFile: string) =>
  desktopRequest<{ identity_file: string; fixed: boolean }>('/ssh/key-permissions', 'POST', { identity_file: identityFile })

/** Trust a machine this Mac has not seen, by the fingerprints the person was shown. */
export const trustSSHHost = (payload: { target: string; port?: number; fingerprints: string[] }) =>
  desktopRequest<{ trusted: number }>('/ssh/trust-host', 'POST', payload)

/** Connect a saved SSH machine with another key file (the old one moved). */
export const setSSHConnectionKey = (connectionId: string, identityFile: string) =>
  desktopRequest<{ ok: boolean }>(`/ssh/connections/${encodeURIComponent(connectionId)}/key`, 'POST', { identity_file: identityFile })

/** Re-checks an SSH machine's sandbox level after running the sudo rule command (#6557). */
export const recheckSSHSandbox = (connectionId: string) =>
  desktopRequest<{ connection_id: string; sandbox: SSHSandboxStatus }>(
    `/ssh/connections/${encodeURIComponent(connectionId)}/sandbox-recheck`,
    'POST',
  )

/** Lists user dev-server ports listening on a connected SSH machine (#6716). */
export async function listSSHPreviewPorts(connectionId: string): Promise<{ ports: SSHPreviewPort[] }> {
  const response = await fetch(
    `${getDesktopApiBaseUrl()}/api/connections/${encodeURIComponent(connectionId)}/api/ssh-preview/ports`,
    { headers: { ...admissionWindowHeaders(), Authorization: `Bearer ${getAuthToken() || ''}` } },
  ).catch(() => { throw new Error('Could not scan ports on this SSH machine.') })
  if (!response.ok) {
    throw new Error(`Could not scan ports on this SSH machine (HTTP ${response.status}).`)
  }
  return response.json()
}

/** Opens (or reuses) a Mac loopback forwarder for a port on a connected SSH machine (#6716). */
export const forwardSSHPreviewPort = (connectionId: string, port: number) =>
  desktopRequest<SSHPreviewForward>(
    `/ssh/connections/${encodeURIComponent(connectionId)}/preview-forward`,
    'POST',
    { port },
  )

/** Fetches live CPU/RAM/disk/chat health from a connected SSH machine (#6718). */
export async function getSSHMachineHealth(connectionId: string): Promise<SSHMachineHealth> {
  const response = await fetch(
    `${getDesktopApiBaseUrl()}/api/connections/${encodeURIComponent(connectionId)}/api/machine/health`,
    { headers: { ...admissionWindowHeaders(), Authorization: `Bearer ${getAuthToken() || ''}` } },
  ).catch(() => { throw new Error('Could not read machine health.') })
  if (!response.ok) throw new Error(`Could not read machine health (HTTP ${response.status}).`)
  return response.json()
}

export type MachineProcessGroup = {
  label: string
  kind: 'chat' | 'agentworks' | 'tool' | 'app'
  session_id?: string
  cpu_percent: number
  mem_bytes: number
  processes: number
}

export type ThisMacResources = { on: boolean; health?: SSHMachineHealth; top?: MachineProcessGroup[] }

/** This Mac's load and what uses it (#8617); `on` is false unless the server's flag is on for this personal Mac. */
export async function getThisMacResources(): Promise<ThisMacResources> {
  const response = await fetch(`${getLocalApiBaseUrl()}/api/machine/this-mac`, {
    headers: { ...admissionWindowHeaders(), Authorization: `Bearer ${getAuthToken() || ''}` },
  }).catch(() => { throw new Error('Could not read this Mac’s load.') })
  if (!response.ok) throw new Error(`Could not read this Mac’s load (HTTP ${response.status}).`)
  return response.json()
}

/** Fetches a redacted log tail from a connected SSH machine (#6718). */
export async function getSSHMachineLogs(connectionId: string, service: 'agent' | 'workspace' | 'vault', lines = 120): Promise<SSHMachineLogs> {
  const response = await fetch(
    `${getDesktopApiBaseUrl()}/api/connections/${encodeURIComponent(connectionId)}/api/machine/logs?service=${encodeURIComponent(service)}&lines=${lines}`,
    { headers: { ...admissionWindowHeaders(), Authorization: `Bearer ${getAuthToken() || ''}` } },
  ).catch(() => { throw new Error('Could not load machine logs.') })
  if (!response.ok) throw new Error(`Could not load machine logs (HTTP ${response.status}).`)
  return response.json()
}

/** Restarts the AgentWorks background service on a saved SSH machine (#6718). */
export const restartSSHMachine = (connectionId: string) =>
  desktopRequest<{ ok: boolean; connection_id: string; service_mgr?: string; survives_reboot?: boolean }>(
    `/ssh/connections/${encodeURIComponent(connectionId)}/restart`,
    'POST',
  )

export const stopSSHAuthSession = (id: string) =>
  desktopRequest<void>(`/ssh/auth-sessions/${encodeURIComponent(id)}`, 'DELETE')

/** Updates saved metadata (such as accent_color) on a desktop or SSH machine connection. */
export const updateDesktopConnection = (connectionId: string, changes: { accent_color?: string }) =>
  desktopRequest<DesktopConnection>(`/${encodeURIComponent(connectionId)}`, 'PATCH', changes)
