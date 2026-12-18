import api from './api'
import type { KnowledgeAccessDecisionRequest, KnowledgeAccessProposal, KnowledgeAccessProposalsResponse, KnowledgeBootstrap, KnowledgeProject } from '../generated/knowledgebase'

// Server-built Brain replies are generated from agent_go/pkg/apicontract/knowledgebase.go. The entry, folder,
// search, access and backup shapes below are Brain tool results and stay hand-written.
export type { KnowledgeAccessProposal, KnowledgeBootstrap, KnowledgeProject } from '../generated/knowledgebase'

export type KnowledgeType = 'skill' | 'fact' | 'note' | 'source'
export type KnowledgeRole = 'reader' | 'editor' | 'owner'
export interface KnowledgeEntry {
  entry_id: string
  path: string
  folder_path: string
  filename: string
  title: string
  type: KnowledgeType
  description: string
  tags: string[]
  version: string
  updated_at: string
  updated_by: string
  backup_status?: string
  // A non-text file (image, PDF, PPTX, XLSX, ...): read whole as content_base64.
  binary?: boolean
}
export interface KnowledgeFolder { folder_id?: string; breadcrumb_only?: boolean; path: string; name: string; effective_role?: KnowledgeRole | '' }
export interface KnowledgeIdentity { id: string; name: string; type: string; disabled?: boolean }
export interface KnowledgeGrant { identity_id: string; role: KnowledgeRole; folder_path: string; inherited: boolean }
export interface KnowledgeAccess { folder_path: string; effective_role: KnowledgeRole | ''; grants: KnowledgeGrant[]; identities: KnowledgeIdentity[]; acl_version: string }
export interface KnowledgeRead { entry: KnowledgeEntry; content?: string; content_base64?: string; size?: number; version: string; start_line?: number; end_line?: number; total_lines?: number }
export interface KnowledgeBackup { configured: boolean; entries: Array<{ entry_id: string; path: string; status: string }>; pending_count?: number; last_backup_error?: string }
export interface KnowledgeListQuery { folder_path: string; type?: string; tag?: string; cursor?: string; limit?: number }

type Page = { items?: Record<string, unknown>[]; next_cursor?: string | null }
export function normalizeKnowledgeRole(role: unknown): KnowledgeRole | '' {
  const value = String(role || '').toLowerCase()
  return value === 'reader' || value === 'editor' || value === 'owner' ? value : ''
}
export function normalizeKnowledgeAccess(data: KnowledgeAccess): KnowledgeAccess {
  return { ...data, effective_role: normalizeKnowledgeRole(data.effective_role), grants: (data.grants || []).map(grant => ({ ...grant, role: normalizeKnowledgeRole(grant.role) as KnowledgeRole })), identities: data.identities || [] }
}
export function normalizeKnowledgeSearch(data: Page & { results?: Array<{ entry: KnowledgeEntry; excerpt?: string }>; matches?: Record<string, unknown>[] }): Array<{ entry: KnowledgeEntry; excerpt?: string }> {
  if (!data.items && data.results) return data.results
  return (data.items || data.matches || []).map(item => ({ entry: (item.entry || item) as KnowledgeEntry, excerpt: String(item.excerpt || item.snippet || '') }))
}

export type BrainAccessMode = KnowledgeProject['brain_access']

export type BrainRepoSource = 'personal' | 'organization' | 'team' | 'project'

export interface BrainRepoItem {
  repo: string
  description?: string
  local_path: string
  readme_summary?: string
  head_sha?: string
  last_synced_at?: string
  synced: boolean
  fts_doc_count?: number
  github_url: string
  source?: BrainRepoSource
  sources?: BrainRepoSource[]
  audience?: 'everyone' | 'teams'
  allowed_teams?: string[]
  allowed_team_names?: string[]
  added_by?: string
  added_at?: string
  access: {
    repo: string
    pull: boolean
    push: boolean
    reason?: string
  }
}

export interface BrainDocumentHit {
  repo: string
  path: string
  title: string
  snippet: string
}

export interface BrainSearchResponse {
  hits: BrainDocumentHit[]
  skipped_repos?: Array<{ repo: string; reason: string }>
}

export interface BrainReposResponse {
  can_manage_personal?: boolean
  repos: BrainRepoItem[]
  can_manage: boolean
  github_connected: boolean
}

export interface CompanyBrainReposResponse {
  admin: boolean
  github_connected: boolean
  repos: BrainRepoItem[]
  available_teams?: Array<{ id: string; name: string }>
}

function kbConfig(
  connection?: string,
  extra: { params?: Record<string, unknown>; signal?: AbortSignal } = {},
) {
  return connection ? { ...extra, connection, skipSessionContext: true } : extra
}

export const knowledgebaseApi = {
  prepareAccess: async (args: Record<string, unknown>, connection?: string): Promise<{ proposal_id: string }> =>
    (await api.post('/api/knowledgebase/manage', args, kbConfig(connection))).data,
  project: async (workspace_path: string, signal?: AbortSignal, connection?: string): Promise<KnowledgeProject> =>
    (await api.get('/api/knowledgebase/project', kbConfig(connection, { params: { workspace_path }, signal }))).data,
  setProjectAccess: async (args: { workspace_path: string; mode: BrainAccessMode; expected_manifest_version: string; request_id: string }, connection?: string): Promise<{ brain_access: BrainAccessMode; manifest_version: string }> =>
    (await api.post('/api/knowledgebase/project', { action: 'set_project_access', ...args }, kbConfig(connection))).data,
  brainRepos: async (workspace_path: string, signal?: AbortSignal, connection?: string): Promise<BrainReposResponse> =>
    (await api.get('/api/brain-repos', kbConfig(connection, { params: { workspace_path }, signal }))).data,
  searchBrainRepos: async (workspace_path: string, query: string, signal?: AbortSignal, connection?: string): Promise<BrainSearchResponse> =>
    (await api.post('/api/brain-repos/search', { workspace_path, query, limit: 20 }, kbConfig(connection, { signal }))).data,
  addBrainRepo: async (workspace_path: string, repo: string, connection?: string): Promise<{ repos: string[]; synced: boolean }> =>
    (await api.post('/api/brain-repos', { workspace_path, action: 'add', repo }, kbConfig(connection))).data,
  removeBrainRepo: async (workspace_path: string, repo: string, connection?: string): Promise<{ repos: string[] }> =>
    (await api.post('/api/brain-repos', { workspace_path, action: 'remove', repo }, kbConfig(connection))).data,
  syncBrainRepo: async (workspace_path: string, repo: string, connection?: string): Promise<unknown> =>
    (await api.post('/api/brain-repos', { workspace_path, action: 'sync', repo }, kbConfig(connection))).data,
  companyBrainRepos: async (signal?: AbortSignal): Promise<CompanyBrainReposResponse> =>
    (await api.get('/api/company-brain-repos', { skipSessionContext: true, signal })).data,
  proposals: async (connection?: string): Promise<KnowledgeAccessProposalsResponse> =>
    (await api.get('/api/knowledgebase/access-proposals', kbConfig(connection))).data,
  confirmAccess: async (id: string, approve: boolean, pat?: string, connection?: string): Promise<unknown> => {
    const body: KnowledgeAccessDecisionRequest = { id, approve, ...(pat ? { pat } : {}) }
    return (await api.post('/api/knowledgebase/access-proposals', body, kbConfig(connection))).data
  },
  bootstrap: async (signal?: AbortSignal, connection?: string): Promise<KnowledgeBootstrap> =>
    (await api.get('/api/knowledgebase/bootstrap', kbConfig(connection, { signal }))).data,
  folders: async (folder_path: string, cursor = '', signal?: AbortSignal, connection?: string): Promise<{ folders: KnowledgeFolder[]; next_cursor?: string }> => {
    const { data } = await api.get<Page & { folders?: KnowledgeFolder[] }>('/api/knowledgebase/folders', kbConfig(connection, { params: { folder_path, depth: 1, cursor, limit: 100 }, signal }))
    return { folders: ((data.items || data.folders || []) as KnowledgeFolder[]).map(folder => ({ ...folder, effective_role: normalizeKnowledgeRole(folder.effective_role) })), next_cursor: data.next_cursor || undefined }
  },
  entries: async (params: KnowledgeListQuery, signal?: AbortSignal, connection?: string): Promise<{ entries: KnowledgeEntry[]; next_cursor?: string }> => {
    const { data } = await api.get<Page & { entries?: KnowledgeEntry[] }>('/api/knowledgebase/entries', kbConfig(connection, { params: { limit: 50, ...params }, signal }))
    return { entries: (data.items ? data.items.filter(item => item.kind === 'entry' || item.entry_id) : data.entries || []) as KnowledgeEntry[], next_cursor: data.next_cursor || undefined }
  },
  readPath: async (path: string, signal?: AbortSignal, connection?: string): Promise<KnowledgeRead> =>
    (await api.get('/api/knowledgebase/read', kbConfig(connection, { params: { path }, signal }))).data,
  read: async (entry_id: string, signal?: AbortSignal, connection?: string): Promise<KnowledgeRead> =>
    (await api.get('/api/knowledgebase/read', kbConfig(connection, { params: { entry_id }, signal }))).data,
  search: async (params: KnowledgeListQuery & { query: string }, signal?: AbortSignal, connection?: string): Promise<{ results: Array<{ entry: KnowledgeEntry; excerpt?: string }>; next_cursor?: string }> => {
    const { data } = await api.get('/api/knowledgebase/search', kbConfig(connection, { params: { limit: 50, ...params }, signal }))
    return { results: normalizeKnowledgeSearch(data), next_cursor: data.next_cursor || undefined }
  },
  access: async (folder_path: string, signal?: AbortSignal, connection?: string): Promise<KnowledgeAccess> =>
    normalizeKnowledgeAccess((await api.get('/api/knowledgebase/access', kbConfig(connection, { params: { folder_path }, signal }))).data),
  backup: async (folder_path: string, signal?: AbortSignal, connection?: string): Promise<KnowledgeBackup> => {
    const { data } = await api.get('/api/knowledgebase/backup', kbConfig(connection, { params: { folder_path }, signal }))
    return { ...data, entries: (data.entries || []).map((entry: { entry_id: string; path: string; status?: string; backup_status?: string }) => ({ ...entry, status: entry.status || entry.backup_status || 'pending' })) }
  },
}

export function knowledgebaseError(error: unknown): string {
  const response = (error as { response?: { data?: { error?: unknown; message?: string } } })?.response?.data
  if (typeof response?.error === 'string') return response.error
  if (response?.error && typeof response.error === 'object' && 'message' in response.error) return String(response.error.message)
  return response?.message || (error instanceof Error ? error.message : 'Could not load Brain. Please try again.')
}
