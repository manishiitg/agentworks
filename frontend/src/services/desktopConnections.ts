import type {
  DesktopInventoryResponse as WireDesktopInventoryResponse,
  DesktopProject as WireDesktopProject,
} from '../generated/sidebar'
import { admissionWindowHeaders } from '../utils/chatDeliveryTelemetry'
import { getDesktopApiBaseUrl, getAuthToken } from './api'
import type { AuthUser } from './api'

export type DesktopSSHInfo = {
  target: string
  port?: number
  remote_user?: string
  remote_home?: string
  remote_sock?: string
  remote_arch?: string
  service_mgr?: string
}

export type DesktopConnection = {
  id: string
  name: string
  server: string
  kind?: 'server' | 'ssh' | string
  ssh?: DesktopSSHInfo
  ssh_state?: 'connecting' | 'online' | 'reconnecting' | 'offline' | string
  ssh_error?: string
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
  status: 'ready' | 'unsupported' | 'auth_required' | 'host_key_changed' | 'unreachable'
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
  has_git: boolean
  has_tmux: boolean
  has_curl: boolean
  has_claude: boolean
  has_codex: boolean
  has_cursor: boolean
  has_systemd_user: boolean
  has_loginctl: boolean
  socket_exists: boolean
  installed: boolean
  existing_users?: SSHExistingUser[]
  default_new_user?: string
  suggested_name?: string
  detected_clis?: string[]
  missing_deps?: string[]
  recommended_mode?: 'connect_existing' | 'normal_user' | 'root_bootstrap'
}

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
}

export type DesktopProject = WireDesktopProject
export type DesktopInventory = WireDesktopInventoryResponse

export async function desktopRequest<T>(path = '', method = 'GET', body?: unknown): Promise<T> {
  const response = await fetch(`${getDesktopApiBaseUrl()}/api/desktop-connections${path}`, {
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

export const listSSHHosts = () =>
  desktopRequest<{ hosts: SSHConfigHost[]; ssh_available: boolean }>('/ssh/hosts')

export const probeSSHHost = (payload: { target: string; port?: number; linux_user?: string }) =>
  desktopRequest<SSHProbeResult>('/ssh/probe', 'POST', payload)

export const startSSHBootstrap = (payload: {
  target: string
  port?: number
  name?: string
  root_mode?: 'create_user' | 'use_existing'
  linux_user?: string
  install_deps?: boolean
}) => desktopRequest<SSHBootstrapJob>('/ssh/bootstrap', 'POST', payload)

export const getSSHBootstrapJob = (jobId: string) =>
  desktopRequest<SSHBootstrapJob>(`/ssh/bootstrap/${encodeURIComponent(jobId)}`)

export const reconnectSSHTunnels = () =>
  desktopRequest<{ reconnecting: number }>('/ssh/reconnect', 'POST')

export const startSSHAuthSession = (payload: { target: string; port?: number }) =>
  desktopRequest<SSHAuthSession>('/ssh/auth-sessions', 'POST', payload)

export const getSSHAuthSession = (id: string) =>
  desktopRequest<SSHAuthSession>(`/ssh/auth-sessions/${encodeURIComponent(id)}`)

export const sendSSHAuthInput = (id: string, input: string) =>
  desktopRequest<void>(`/ssh/auth-sessions/${encodeURIComponent(id)}/input`, 'POST', { input })

export const stopSSHAuthSession = (id: string) =>
  desktopRequest<void>(`/ssh/auth-sessions/${encodeURIComponent(id)}`, 'DELETE')
