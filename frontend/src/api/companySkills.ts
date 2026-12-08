import api from '../services/api'

/** Standalone Company Skills registry (#6524, #6534): reusable skill folders shared company-wide, separate from Brain. */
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
  has_scripts: boolean
  file_count: number
  updated_at: string
  updated_by: string
}

export type CompanySkillPackage = CompanySkillSummary & {
  files: CompanySkillFile[]
}

export type CompanySkillsListResponse = {
  skills: CompanySkillSummary[]
  can_publish: boolean
  can_publish_scripts: boolean
}

export const companySkillsApi = {
  list: async (query?: string): Promise<CompanySkillsListResponse> =>
    (await api.get<CompanySkillsListResponse>('/api/company-skills', { params: query ? { query } : undefined })).data,
  get: async (slug: string): Promise<CompanySkillPackage> =>
    (await api.get<CompanySkillPackage>(`/api/company-skills/${encodeURIComponent(slug)}`)).data,
  publish: async (payload: { slug?: string; files: CompanySkillFile[] }): Promise<CompanySkillSummary> =>
    (await api.post<CompanySkillSummary>('/api/company-skills', payload)).data,
  remove: async (slug: string): Promise<void> => {
    await api.delete(`/api/company-skills/${encodeURIComponent(slug)}`)
  },
}
