// Your AI accounts on a connected server, reached from the Mac app through its saved connection to that server
// (/api/connections/<server>/…, desktop_connections.go). Each call is the server's own route, so the server decides
// who you are there, whether it allows your own accounts and who you may share with. A pasted key goes from this
// page to the Mac's backend and on to the server; it is never kept on the Mac.
import axios from 'axios'
import { connectionApiBase, getAuthToken } from './api'
import { admissionWindowHeaders } from '../utils/chatDeliveryTelemetry'
import type {
  MacAppLending,
  PromoteServerLoginResult,
  ProviderAccountSharing,
  ProviderAccountStatus,
  ProviderAvailableTo,
  ProviderConnection,
  ProviderSetupSession,
  ProviderShareTargets,
  ServerLoginState,
  SignOutAccountResult,
} from './llm-config-api'

function client(serverId: string) {
  return axios.create({
    baseURL: connectionApiBase(serverId),
    timeout: 30000,
    headers: { ...admissionWindowHeaders(), Authorization: `Bearer ${getAuthToken() || ''}`, 'Content-Type': 'application/json' },
  })
}

export type NewServerAccount = { provider: string; display_name: string; credential?: string; auth_method?: string; sharing?: ProviderAccountSharing }

export const serverAccounts = (serverId: string) => ({
  listAll: async (refresh = false): Promise<ProviderConnection[]> =>
    ((await client(serverId).get('/api/provider-connections', { params: refresh ? { refresh: 'true' } : undefined })).data?.connections as ProviderConnection[] ?? []),
  list: async (provider: string): Promise<ProviderConnection[]> =>
    ((await client(serverId).get('/api/provider-connections')).data?.connections as ProviderConnection[] ?? []).filter(record => record.provider === provider),
  add: async (account: NewServerAccount): Promise<ProviderConnection> => (await client(serverId).post('/api/provider-connections', account)).data,
  updateAccount: async (
    id: string,
    changes: {
      display_name?: string
      credential?: string
      sharing?: ProviderAccountSharing
      allowed_models?: string[]
      accent_color?: string
      paused?: boolean
      max_effort?: string
      available_to?: ProviderAvailableTo | null
      token_limits?: { daily: number; weekly: number }
    },
  ): Promise<void> => {
    await client(serverId).patch(`/api/provider-connections/${encodeURIComponent(id)}`, changes)
  },
  setSharing: async (id: string, sharing: ProviderAccountSharing): Promise<void> => { await client(serverId).patch(`/api/provider-connections/${encodeURIComponent(id)}`, { sharing }) },
  remove: async (id: string): Promise<void> => { await client(serverId).delete(`/api/provider-connections/${encodeURIComponent(id)}`) },
  getStatus: async (id: string, verify = false): Promise<ProviderAccountStatus> =>
    (await client(serverId).get(`/api/provider-connections/${encodeURIComponent(id)}/status`, {
      params: verify ? { verify: '1' } : undefined,
      timeout: verify ? 120000 : 30000,
    })).data,
  signOut: async (id: string, opts?: { include_mac_app?: boolean; clear_saved_key?: boolean }): Promise<SignOutAccountResult> =>
    (await client(serverId).post(`/api/provider-connections/${encodeURIComponent(id)}/sign-out`, opts ?? {})).data,
  getMacAppLending: async (provider: string): Promise<MacAppLending> =>
    (await client(serverId).get(`/api/model-proxy/${encodeURIComponent(provider)}/mac-app`)).data,
  setMacAppLending: async (provider: string, action: 'sign_in' | 'sign_out' | 'finish', callbackUrl?: string): Promise<MacAppLending> =>
    (await client(serverId).post(`/api/model-proxy/${encodeURIComponent(provider)}/mac-app`, { action, ...(callbackUrl ? { callback_url: callbackUrl } : {}) })).data,
  getServerLogin: async (id: string): Promise<ServerLoginState> =>
    (await client(serverId).get(`/api/provider-connections/${encodeURIComponent(id)}/server-login`)).data,
  startServerLogin: async (id: string): Promise<ServerLoginState> =>
    (await client(serverId).post(`/api/provider-connections/${encodeURIComponent(id)}/server-login`)).data,
  promoteToCompany: async (id: string): Promise<PromoteServerLoginResult> =>
    (await client(serverId).post(`/api/provider-connections/${encodeURIComponent(id)}/promote-to-company`)).data,
  shareTargets: async (): Promise<ProviderShareTargets> => {
    const data = (await client(serverId).get('/api/provider-connections/share-targets')).data
    return { workflows: data?.workflows || [], crews: data?.crews || [], users: data?.users || [] }
  },
  // The sign-in / terminal window: the server runs the program's own CLI for the account; it streams through the connection.
  startSetup: async (provider: string, action: 'authenticate' | 'inspect', accountId: string, replaceRunning = false): Promise<ProviderSetupSession> =>
    (await client(serverId).post('/api/provider-setup/sessions', { provider, action, connection_id: accountId, cols: 100, rows: 24, replace_running: replaceRunning || undefined })).data.session,
  // Installs a coding CLI for the machine's own account (an SSH machine set up from this Mac; the server refuses
  // anywhere installs are managed by deployment).
  startInstall: async (provider: string, replaceRunning = false): Promise<ProviderSetupSession> =>
    (await client(serverId).post('/api/provider-setup/sessions', { provider, action: 'install', cols: 100, rows: 24, replace_running: replaceRunning || undefined })).data.session,
  startSignIn: async (provider: string, accountId: string, replaceRunning = false): Promise<ProviderSetupSession> =>
    (await client(serverId).post('/api/provider-setup/sessions', { provider, action: 'authenticate', connection_id: accountId, cols: 100, rows: 24, replace_running: replaceRunning || undefined })).data.session,
  cancelSignIn: async (sessionId: string): Promise<void> => { await client(serverId).delete(`/api/provider-setup/sessions/${encodeURIComponent(sessionId)}`) },
  signInStreamUrl: (sessionId: string): string => {
    const url = new URL(`${connectionApiBase(serverId).replace(/^http/i, 'ws')}/api/provider-setup/sessions/${encodeURIComponent(sessionId)}/stream`)
    const token = getAuthToken()
    if (token) url.searchParams.set('token', token)
    return url.toString()
  },
})
