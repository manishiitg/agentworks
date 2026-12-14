import axios from 'axios'
import type { CrewWorkflowUses, CrewWorkflowUsesItem } from '../generated/crew-inspection'
import { getApiBaseUrl, getAuthToken } from '../services/api'

/** One input, key or app. `ready` is the server's answer to "would a run started now get it"; key values never come here. */
/** What a saved Crew workflow uses, as the server works it out from the same settings its run reads. */
export type { CrewWorkflowUses, CrewWorkflowUsesItem }

function config() {
  const token = getAuthToken()
  return { baseURL: getApiBaseUrl(), headers: token ? { Authorization: `Bearer ${token}` } : {} }
}

export const crewWorkflowUsesApi = {
  get: (workspacePath: string) => axios.get<CrewWorkflowUses>('/api/crew-workflow-uses', { ...config(), params: { workspace_path: workspacePath } }).then(response => response.data),
}
