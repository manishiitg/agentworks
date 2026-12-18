import api from './api'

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
}

export function knowledgebaseError(error: unknown): string {
  const response = (error as { response?: { data?: { error?: unknown; message?: string } } })?.response?.data
  if (typeof response?.error === 'string') return response.error
  if (response?.error && typeof response.error === 'object' && 'message' in response.error) return String(response.error.message)
  return response?.message || (error instanceof Error ? error.message : 'Could not load Brain. Please try again.')
}
