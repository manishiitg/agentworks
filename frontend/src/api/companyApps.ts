import api from '../services/api'

/** Company apps (#6340): the apps an administrator picked; every project offers them with one-click Connect. */
export type AdminCompanyApp = { name: string; needs_company_app: boolean; app_key?: string; ready: boolean; in_catalog: boolean; added_by?: string; added_at?: string; signs_in?: 'each' | 'company'; vault_kind?: string; vault_item?: string; vault_label?: string }
/** Built-in apps every project gets without a pick; requests are people's open asks for access (Brain, company accounts). */
export type AdminBuiltinApp = { name: string; kind: 'sign_in' | 'brain'; ready: boolean }
export type AdminCompanyAppRequest = { id: string; app: string; person: string; project?: string; at: string }
/** A company Vault connection (mcp) or key (shared_secret) an admin can make one company account. */
export type CompanyVaultItem = { kind: 'mcp' | 'shared_secret'; id: string; label: string }
export type CompanyAppSignIn = { signs_in: 'each' } | { signs_in: 'company'; vault_kind: string; vault_item: string }
export type AdminCatalogApp = { name: string; needs_company_app: boolean }
export type AdminCompanyApps = { apps: AdminCompanyApp[]; catalog: AdminCatalogApp[]; redirect_uri?: string; builtins?: AdminBuiltinApp[]; requests?: AdminCompanyAppRequest[] }

/** One company app as the signed-in person sees it in a project. The server decides the state. */
export type CompanyAppState = 'connected' | 'use_here' | 'sign_in_again' | 'connect' | 'waiting_for_admin' | 'ask_access' | 'asked' | 'not_here'
export type PersonCompanyApp = { name: string; state: CompanyAppState; connection_id?: string; hidden?: boolean; needs_you?: boolean; opens?: string; company_account?: boolean }
/** to_connect: apps that need one click from the person (the plug button's dot); panel_hidden: they hid the panel row. */
export type PersonCompanyApps = { apps: PersonCompanyApp[]; collapsed: boolean; panel_hidden?: boolean; to_connect?: number }
export type CompanyAppConnectResult = { name: string; connected?: boolean; asked?: boolean; open?: string; auth_url?: string; connection_id?: string; message?: string; setup?: { message?: string; redirect_uri?: string } }

export const companyAppsApi = {
  adminList: async (): Promise<AdminCompanyApps> => (await api.get<AdminCompanyApps>('/api/admin/company-apps')).data,
  add: async (name: string, who?: CompanyAppSignIn) => { const url = `/api/admin/company-apps/${encodeURIComponent(name)}`; await (who ? api.put(url, who) : api.put(url)) },
  vaultItems: async (): Promise<CompanyVaultItem[]> => (await api.get<{ items: CompanyVaultItem[] }>('/api/admin/company-apps-vault')).data.items || [],
  closeRequest: async (id: string) => { await api.delete(`/api/admin/company-app-requests/${encodeURIComponent(id)}`) },
  remove: async (name: string) => { await api.delete(`/api/admin/company-apps/${encodeURIComponent(name)}`) },
  saveApp: async (key: string, clientID: string, clientSecret: string) => { await api.put(`/api/admin/mcp-apps/${encodeURIComponent(key)}`, { client_id: clientID, client_secret: clientSecret }) },
  mine: async (workspacePath: string): Promise<PersonCompanyApps> => (await api.get<PersonCompanyApps>('/api/company-apps', { params: { workspace_path: workspacePath } })).data,
  view: async (change: { name?: string; hidden?: boolean; collapsed?: boolean; panel_hidden?: boolean }) => { await api.post('/api/company-apps/view', change) },
  connect: async (workspacePath: string, name: string): Promise<CompanyAppConnectResult> => (await api.post<CompanyAppConnectResult>('/api/company-apps/connect', { workspace_path: workspacePath, name })).data,
}

/** Only http(s) sign-in links are opened. */
export function safeSignInURL(url?: string): string | undefined {
  try { const parsed = new URL(url || ''); return parsed.protocol === 'https:' || parsed.protocol === 'http:' ? parsed.href : undefined }
  catch { return undefined }
}
