import api from '../services/api'

/** Standalone Company Skills registry (#6524, #6534, #6596): reusable skill folders with per-user ACLs & auto-updates, separate from Brain. */
export type CompanySkillAccess = 'company' | 'users'

export type CompanySkillFile = {
  path: string
  content?: string
  content_base64?: string
}

export type CompanySkillSummary = {
  slug: string
  name: string
  description: string
  version: string
  display_version?: string
  has_scripts: boolean
  file_count: number
  published_by?: string
  published_by_name?: string
  published_by_email?: string
  updated_at: string
  updated_by: string
  updated_by_name?: string
  access?: CompanySkillAccess
  allowed_users?: string[]
  allowed_user_names?: string[]
  allowed_teams?: string[]
  allowed_team_names?: string[]
}

export function formatCompanySkillVersion(skill: Pick<CompanySkillSummary, 'display_version' | 'version'>): string {
  const dv = (skill.display_version ?? '').trim().replace(/^v/i, '')
  if (dv) return `v${dv}`
  return 'v1.0'
}

export type CompanySkillPackage = CompanySkillSummary & {
  files: CompanySkillFile[]
}

export type CompanySkillsListResponse = {
  skills: CompanySkillSummary[]
  available?: boolean
  reason?: string
  server_name?: string
  error_message?: string
  can_publish: boolean
  can_publish_scripts: boolean
  current_user_id?: string
  is_admin?: boolean
}

export type CompanyDirectoryUser = {
  id: string
  username: string
  email?: string
}

export type PluginNotice = { id: string; digest: string; name: string; notice: string; publisher?: string; audience: 'Team' | 'Company'; description?: string }
export const companySkillsApi = {
  notices: async (workspace: string, project: string, dismiss?: string): Promise<PluginNotice[]> =>
    (await api.post('/api/company-skills/notices', { workspace_path: workspace, project, dismiss })).data.notices ?? [],
  list: async (query?: string, workspacePath?: string): Promise<CompanySkillsListResponse> => {
    const params: Record<string, string> = {}
    if (query) params.query = query
    if (workspacePath) params.workspace_path = workspacePath
    return (await api.get<CompanySkillsListResponse>('/api/company-skills', {
      params: Object.keys(params).length > 0 ? params : undefined,
    })).data
  },
  get: async (slug: string, workspacePath?: string): Promise<CompanySkillPackage> =>
    (await api.get<CompanySkillPackage>(`/api/company-skills/${encodeURIComponent(slug)}`, {
      params: workspacePath ? { workspace_path: workspacePath } : undefined,
    })).data,
  publish: async (payload: {
    slug?: string
    files: CompanySkillFile[]
    access?: CompanySkillAccess
    allowed_users?: string[]
  }): Promise<CompanySkillSummary> =>
    (await api.post<CompanySkillSummary>('/api/company-skills', payload)).data,
  updateAccess: async (slug: string, access: CompanySkillAccess, allowedUsers: string[]): Promise<CompanySkillSummary> =>
    (await api.put<CompanySkillSummary>(`/api/company-skills/${encodeURIComponent(slug)}/access`, {
      access,
      allowed_users: access === 'users' ? allowedUsers : [],
    })).data,
  installIntoWorkspace: async (
    slug: string,
    workspacePath: string,
    reset = false,
  ): Promise<{ installed: boolean; slug: string; version: string; files: number }> =>
    (await api.post<{ installed: boolean; slug: string; version: string; files: number }>(
      `/api/company-skills/${encodeURIComponent(slug)}/install`,
      { reset },
      { params: { workspace_path: workspacePath } },
    )).data,
  detachFromWorkspace: async (
    slug: string,
    workspacePath: string,
  ): Promise<{ detached: boolean; slug: string }> =>
    (await api.post<{ detached: boolean; slug: string }>(
      `/api/company-skills/${encodeURIComponent(slug)}/detach`,
      {},
      { params: { workspace_path: workspacePath } },
    )).data,
  remove: async (slug: string): Promise<void> => {
    await api.delete(`/api/company-skills/${encodeURIComponent(slug)}`)
  },
  listDirectoryUsers: async (): Promise<CompanyDirectoryUser[]> =>
    (await api.get<{ users?: CompanyDirectoryUser[] }>('/api/users/directory')).data?.users || [],
}
