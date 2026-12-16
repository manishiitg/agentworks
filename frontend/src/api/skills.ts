import axios from 'axios';
import { getApiBaseUrl, getAuthToken } from '../services/api';
import type {
  Skill,
  ImportSkillRequest,
  ImportSkillResponse,
  ValidateSkillRequest,
  ValidateSkillResponse,
  ListSkillsResponse,
  RuntimeSkillsResponse,
} from '../types/skills';

const API_BASE_URL = getApiBaseUrl();

const api = axios.create({
  baseURL: API_BASE_URL,
  headers: {
    'Content-Type': 'application/json',
  },
});

// Add auth token interceptor
api.interceptors.request.use((config) => {
  config.baseURL = getApiBaseUrl()
  const authToken = getAuthToken()
  if (authToken && config.headers) {
    config.headers['Authorization'] = `Bearer ${authToken}`
  }
  return config
})

export interface PluginCatalog {
  plugins: { id: string; command: string; description: string; installed: boolean }[]
  can_manage: boolean
}

export interface PackageSkill {
  name: string
  alias: string
  description: string
  hash: string
  scripts?: string[]
  files: number
  setup?: boolean
}

export interface PackageRelease {
  component_digest?: string
  pull_read?: boolean
  format?: string
  unavailable?: string[]
  adapters?: { provider: string; version?: string; host: string; transport: string; native_if_prepared: boolean; reason: string }[]
  id: string
  name: string
  version: string
  digest: string
  source: string
  choice: string
  skills: PackageSkill[]
}

export interface PluginInventory {
  scope: 'project' | 'personal'
  digest: string
  guides: Record<string, 'available' | 'local_override' | 'project_override' | 'hidden' | 'content_unavailable'>
}
export interface PluginRecord {
  archived?: boolean
  share_state?: 'active' | 'update' | 'withdrawn' | 'unverified'
  can_keep?: boolean
  can_rollback?: boolean
  update_available?: boolean
  hidden?: boolean
  scope?: PluginInventory['scope']
  inventory?: PluginInventory
  current: PackageRelease
  previous?: PackageRelease
}
export interface PackageAction {
  scope?: PluginInventory['scope']
  include_inventory?: boolean
  action: 'resolve' | 'list' | 'inspect' | 'install' | 'keep' | 'remove' | 'rollback' | 'hide' | 'show'
  source?: string
  archive?: string
  choice?: string
  id?: string
  base?: string
  digest?: string
  selected?: string[]
}
export interface PackageResponse { withdrawals?: string[]; cleanup_incomplete?: boolean; resolved_scope?: PluginInventory['scope']; plugins?: { id: string; digest: string; state: string }[]; personal_available?: boolean; personal?: PluginRecord[]; inventory?: Record<string, PluginInventory>; installed: PluginRecord[]; preview?: PackageRelease & { choices?: string[] } }

export const skillsApi = {
  packages: async (workspacePath: string, request: PackageAction, withdrawals = false): Promise<PackageResponse> => {
    return (await api.post('/api/skills/plugins/packages', request, { params: { workspace_path: workspacePath, withdrawals: withdrawals ? 1 : undefined } })).data
  },
  defaultPlugins: async (workspacePath: string, change?: { id: string; installed: boolean }): Promise<PluginCatalog> => {
    const url = '/api/skills/plugins/defaults'
    const config = { params: { workspace_path: workspacePath } }
    return (change ? await api.put(url, change, config) : await api.get(url, config)).data
  },
  shortcut: async (workspace: string, session: string, provider: string | undefined, shortcut: string, id: string): Promise<NativeSkillCatalog> => {
    return (await api.put('/api/skills/invocation', { shortcut, id }, { params: { workspace_path: workspace, session_id: session, provider } })).data
  },
  invocation: async (workspacePath: string, sessionId: string, provider?: string, options?: { waitShared?: boolean }): Promise<NativeSkillCatalog> => {
    return (await api.get('/api/skills/invocation', { params: { workspace_path: workspacePath, session_id: sessionId, provider, wait_shared: options?.waitShared ? 1 : undefined } })).data
  },
  folder: async (workspacePath: string, files: File[], importing: boolean): Promise<{ document?: string; name?: string; files?: string[]; success?: boolean; skill_name?: string }> => {
    const data = new FormData()
    data.append('paths', JSON.stringify(files.map(file => file.webkitRelativePath)))
    files.forEach((file,index) => data.append(`file${index}`,file))
    return (await api.post(`/api/skills/${importing ? 'import-folder' : 'validate-folder'}`,data,{ params: { workspace_path: workspacePath }, headers: { 'Content-Type': 'multipart/form-data' } })).data
  },
  discover: async (workspacePath: string, provider: string, id?: string): Promise<NativeSkillDiscovery | DiscoveredSkill> => {
    return (await api.get('/api/skills/discover', { params: { workspace_path: workspacePath, provider, id } })).data
  },
  importDiscovered: async (workspacePath: string, provider: string, id: string): Promise<ImportSkillResponse> => {
    return (await api.post('/api/skills/discover', { id }, { params: { workspace_path: workspacePath, provider } })).data
  },
  workspaceSummary: async (workspacePath: string): Promise<{ custom_count: number; total: number }> => {
    return (await api.get('/api/skills', { params: { workspace_path: workspacePath, summary: true } })).data;
  },
  runtimeSkills: async (workspacePath: string, sessionId?: string | null): Promise<RuntimeSkillsResponse> => {
    const response = await api.get('/api/skills/runtime', { params: { workspace_path: workspacePath, session_id: sessionId || undefined } });
    return response.data;
  },

  runtimeSkillFile: async (workspacePath: string, sessionId: string, file: string): Promise<{ path: string; content: string; session_id: string }> => {
    const response = await api.get('/api/skills/runtime', { params: { workspace_path: workspacePath, session_id: sessionId, file } });
    return response.data;
  },
  // List all skills
  listSkills: async (workspacePath?: string | null, places = false): Promise<ListSkillsResponse> => {
    if (!workspacePath) return { skills: [], total: 0, usage: {} };
    const response = await api.get('/api/skills', { params: { workspace_path: workspacePath, places: places || undefined } });
    return response.data;
  },

  /** Where the person can use one of their skills (#7107): all their computers, this Mac only, in this project too (add), or none (remove). */
  setPlace: async (name: string, workspacePath: string, place: SkillPlace, replace = false): Promise<{ moved: boolean; needs_replace?: boolean; message: string }> => {
    return (await api.post(`/api/skills/${encodeURIComponent(name)}/place`, { place, replace }, { params: { workspace_path: workspacePath } })).data;
  },

  // Get a specific skill by name
  getSkill: async (name: string, workspacePath: string): Promise<Skill> => {
    const response = await api.get(`/api/skills/${encodeURIComponent(name)}`, { params: { workspace_path: workspacePath } });
    return response.data;
  },

  // Import a skill from GitHub
  importSkill: async (request: ImportSkillRequest, workspacePath: string): Promise<ImportSkillResponse> => {
    const response = await api.post('/api/skills/import', request, { params: { workspace_path: workspacePath } });
    return response.data;
  },

  // Validate a GitHub URL before importing
  validateSkill: async (request: ValidateSkillRequest, workspacePath: string): Promise<ValidateSkillResponse> => {
    const response = await api.post('/api/skills/validate', request, { params: { workspace_path: workspacePath } });
    return response.data;
  },

  // Validate a skill from uploaded zip file
  validateSkillZip: async (file: File, workspacePath: string): Promise<ValidateSkillResponse> => {
    const formData = new FormData();
    formData.append('file', file);
    const response = await api.post('/api/skills/validate-zip', formData, {
      headers: { 'Content-Type': 'multipart/form-data' }, params: { workspace_path: workspacePath }
    });
    return response.data;
  },

  // Import a skill from uploaded zip file
  importSkillZip: async (file: File, workspacePath: string): Promise<ImportSkillResponse> => {
    const formData = new FormData();
    formData.append('file', file);
    const response = await api.post('/api/skills/import-zip', formData, {
      headers: { 'Content-Type': 'multipart/form-data' }, params: { workspace_path: workspacePath }
    });
    return response.data;
  },

  // Delete a skill
  deleteSkill: async (name: string, workspacePath: string): Promise<void> => {
    await api.delete(`/api/skills/${encodeURIComponent(name)}`, { params: { workspace_path: workspacePath } });
  },
};

export type SkillPlace = 'all' | 'mac' | 'add' | 'remove'

export interface DiscoveredSkill {
  id: string; name: string; description: string; source: string; user_invocable: boolean
  document?: string; files?: string[]
}
export interface NativeSkillDiscovery { skills: DiscoveredSkill[]; message: string }
export interface NativeSkillChoice { shortcut?: string; group?: { id: string; name: string }; argument_hint?: string; id: string; name: string; description: string; source: string; provider: string }
export interface PluginShortcut { choices: { id: string; name: string; description: string }[]; selected?: string; saved: boolean }
export interface NativeSkillCatalog { shortcuts?: Record<string, PluginShortcut>; shortcut_error?: boolean; shared_pending?: boolean; skills: NativeSkillChoice[]; provider: string; prepared: boolean; supported: boolean; message: string }

export default skillsApi;
